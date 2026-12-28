package nats

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	gocamel "github.com/tranchida/gocamel"
)

// Well-known Camel NATS & JetStream headers and exchange properties.
const (
	CamelNATSReplyTo          = "CamelNATSReplyTo"
	CamelNATSStream           = "CamelNATSStream"
	CamelNATSConsumer         = "CamelNATSConsumer"
	CamelNATSStreamSequence   = "CamelNATSStreamSequence"
	CamelNATSConsumerSequence = "CamelNATSConsumerSequence"
	CamelNATSNumDelivered     = "CamelNATSNumDelivered"
	CamelNATSNumPending       = "CamelNATSNumPending"
	CamelNATSTimestamp        = "CamelNATSTimestamp"
	CamelNATSMessageID        = "CamelNATSMessageID"
	CamelNATSDuplicate        = "CamelNATSDuplicate"

	// CamelNATSJetStreamAck is the Exchange property holding the JetStreamAck
	// handle for messages delivered by a JetStream consumer.
	CamelNATSJetStreamAck = "CamelNATSJetStreamAck"

	// Diagnostic headers added to messages routed to a JetStream DLQ subject
	// when maxDeliver is exhausted.
	HeaderDLQOriginalSubject  = "X-DLQ-Original-Subject"
	HeaderDLQOriginalStream   = "X-DLQ-Original-Stream"
	HeaderDLQOriginalSequence = "X-DLQ-Original-Sequence"
	HeaderDLQDeliveryCount    = "X-DLQ-Delivery-Count"
	HeaderDLQError            = "X-DLQ-Error"
)

// AckPolicy controls how the JetStream consumer settles delivered messages
// with the broker. The server-side JetStream consumer always uses
// jetstream.AckExplicitPolicy so reliable delivery, retries and DLQ work.
type AckPolicy string

const (
	// AckPolicyAuto settles messages automatically via GoCamel's UnitOfWork
	// (Exchange Synchronization): Ack on success or dead-letter, Nak/NakWithDelay
	// on transient failure, and DLQ/Term once maxDeliver is exhausted.
	AckPolicyAuto AckPolicy = "auto"

	// AckPolicyManual delegates settlement to route processors via
	// GetJetStreamAck(exchange). Unsettled messages are redelivered by NATS
	// after ackWait expires.
	AckPolicyManual AckPolicy = "manual"
)

// JetStreamAck exposes explicit acknowledgement controls for a JetStream
// message attached to an Exchange. Terminal transitions (Ack, DoubleAck, Nak,
// NakWithDelay, Term, TermWithReason) are guarded by sync.Once so a message is
// settled at most once.
type JetStreamAck interface {
	Ack() error
	DoubleAck(ctx context.Context) error
	Nak() error
	NakWithDelay(delay time.Duration) error
	Term() error
	TermWithReason(reason string) error
	InProgress() error
	Settled() bool
}

// GetJetStreamAck retrieves the JetStreamAck handle from an Exchange created by
// a JetStream consumer.
func GetJetStreamAck(exchange *gocamel.Exchange) (JetStreamAck, bool) {
	if exchange == nil {
		return nil, false
	}
	v, ok := exchange.GetProperty(CamelNATSJetStreamAck)
	if !ok {
		return nil, false
	}
	ack, ok := v.(JetStreamAck)
	return ack, ok
}

const (
	defaultPublishTimeout = 5 * time.Second
	defaultAckOpTimeout   = 5 * time.Second
	defaultStopFlushWait  = 2 * time.Second
	defaultPrefetch       = 1
	maxDLQReasonLen       = 256
)

// sensitiveOutboundHeaders are exchange headers carrying credentials or session
// state. They are never forwarded to the NATS broker unless explicitly allowed,
// matching components/kafka and components/stomp.
var sensitiveOutboundHeaders = map[string]bool{
	"authorization":       true,
	"cookie":              true,
	"proxy-authorization": true,
	"set-cookie":          true,
	"www-authenticate":    true,
}

// reservedNATSHeaders are NATS / JetStream protocol headers controlled by
// dedicated component options (such as msgIdHeader) rather than arbitrary
// exchange headers.
var reservedNATSHeaders = map[string]bool{
	"nats-msg-id":                        true,
	"nats-expected-stream":               true,
	"nats-expected-last-msg-id":          true,
	"nats-expected-last-sequence":        true,
	"nats-expected-last-subject-sequence": true,
	"nats-rollup":                        true,
	"nats-ttl":                           true,
	"status":                             true,
	"description":                        true,
}

type jetStreamAck struct {
	msg     jetstream.Msg
	once    sync.Once
	settled atomic.Bool
	err     error
}

func newJetStreamAck(msg jetstream.Msg) *jetStreamAck {
	return &jetStreamAck{msg: msg}
}

func (a *jetStreamAck) settle(fn func() error) error {
	var called bool
	a.once.Do(func() {
		called = true
		a.settled.Store(true)
		a.err = fn()
	})
	if called {
		return a.err
	}
	return nil
}

func (a *jetStreamAck) Ack() error {
	return a.settle(a.msg.Ack)
}

func (a *jetStreamAck) DoubleAck(ctx context.Context) error {
	return a.settle(func() error { return a.msg.DoubleAck(ctx) })
}

func (a *jetStreamAck) Nak() error {
	return a.settle(a.msg.Nak)
}

func (a *jetStreamAck) NakWithDelay(delay time.Duration) error {
	return a.settle(func() error { return a.msg.NakWithDelay(delay) })
}

func (a *jetStreamAck) Term() error {
	return a.settle(a.msg.Term)
}

func (a *jetStreamAck) TermWithReason(reason string) error {
	return a.settle(func() error { return a.msg.TermWithReason(reason) })
}

func (a *jetStreamAck) InProgress() error {
	if a.settled.Load() {
		return nil
	}
	return a.msg.InProgress()
}

func (a *jetStreamAck) Settled() bool {
	return a.settled.Load()
}

// jetStreamSync integrates JetStream settlement into GoCamel's UnitOfWork
// (Exchange.AddSynchronization / CompleteExchange).
type jetStreamSync struct {
	endpoint *NATSEndpoint
	js       jetstream.JetStream
	msg      jetstream.Msg
	meta     *jetstream.MsgMetadata
	ack      *jetStreamAck
	ctx      context.Context
}

func (s *jetStreamSync) ackMessage() error {
	if s.endpoint.doubleAck {
		ackCtx, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), defaultAckOpTimeout)
		defer cancel()
		return s.ack.DoubleAck(ackCtx)
	}
	return s.ack.Ack()
}

func (s *jetStreamSync) nakMessage() error {
	if s.endpoint.nakDelay > 0 {
		return s.ack.NakWithDelay(s.endpoint.nakDelay)
	}
	return s.ack.Nak()
}

func (s *jetStreamSync) OnComplete(_ *gocamel.Exchange) {
	if s.ack.Settled() {
		return
	}
	if err := s.ackMessage(); err != nil {
		gocamel.LogError("nats jetstream: ack failed",
			"uri", s.endpoint.URI(),
			"subject", s.msg.Subject(),
			"error", err,
		)
	}
}

func (s *jetStreamSync) OnFailure(exchange *gocamel.Exchange) {
	if s.ack.Settled() {
		return
	}
	if gocamel.IsDeadLettered(exchange) {
		// Route-level DeadLetterChannel already routed the failed exchange;
		// acknowledging prevents duplicate dead-lettering on redelivery.
		if err := s.ackMessage(); err != nil {
			gocamel.LogError("nats jetstream: ack after dead-letter failed",
				"uri", s.endpoint.URI(),
				"subject", s.msg.Subject(),
				"error", err,
			)
		}
		return
	}

	if s.endpoint.maxDeliver > 0 && s.meta != nil && s.meta.NumDelivered >= uint64(s.endpoint.maxDeliver) {
		if s.endpoint.dlqSubject != "" {
			if err := s.publishDLQ(exchange.Error); err != nil {
				gocamel.LogError("nats jetstream: DLQ publish failed; message not acknowledged",
					"uri", s.endpoint.URI(),
					"subject", s.msg.Subject(),
					"dlq_subject", s.endpoint.dlqSubject,
					"delivery_count", s.meta.NumDelivered,
					"error", err,
				)
				if nakErr := s.nakMessage(); nakErr != nil {
					gocamel.LogError("nats jetstream: nak after DLQ failure failed",
						"uri", s.endpoint.URI(),
						"error", nakErr,
					)
				}
				return
			}
			if err := s.ackMessage(); err != nil {
				gocamel.LogError("nats jetstream: ack after DLQ publish failed",
					"uri", s.endpoint.URI(),
					"subject", s.msg.Subject(),
					"error", err,
				)
			}
			return
		}

		reason := sanitizeDLQHeaderValue(errorString(exchange.Error))
		if len(reason) > maxDLQReasonLen {
			reason = reason[:maxDLQReasonLen]
		}
		var err error
		if reason != "" {
			err = s.ack.TermWithReason(reason)
		} else {
			err = s.ack.Term()
		}
		if err != nil {
			gocamel.LogError("nats jetstream: term after maxDeliver failed",
				"uri", s.endpoint.URI(),
				"subject", s.msg.Subject(),
				"error", err,
			)
		}
		return
	}

	if err := s.nakMessage(); err != nil {
		gocamel.LogError("nats jetstream: nak failed",
			"uri", s.endpoint.URI(),
			"subject", s.msg.Subject(),
			"error", err,
		)
	}
}

func (s *jetStreamSync) publishDLQ(cause error) error {
	dlqTimeout := s.endpoint.publishTimeout
	if dlqTimeout <= 0 {
		dlqTimeout = defaultPublishTimeout
	}
	dlqCtx, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), dlqTimeout)
	defer cancel()

	// Preserve original payload bytes and non-internal headers so the DLQ entry
	// can be inspected or replayed faithfully.
	hdr := make(nats.Header)
	for k, vals := range s.msg.Headers() {
		if reservedNATSHeaders[strings.ToLower(k)] {
			continue
		}
		if len(vals) > 0 {
			cp := make([]string, len(vals))
			copy(cp, vals)
			hdr[k] = cp
		}
	}
	hdr[HeaderDLQOriginalSubject] = []string{sanitizeDLQHeaderValue(s.msg.Subject())}
	if s.meta != nil {
		hdr[HeaderDLQOriginalStream] = []string{sanitizeDLQHeaderValue(s.meta.Stream)}
		hdr[HeaderDLQOriginalSequence] = []string{strconv.FormatUint(s.meta.Sequence.Stream, 10)}
		hdr[HeaderDLQDeliveryCount] = []string{strconv.FormatUint(s.meta.NumDelivered, 10)}
	}
	if errMsg := sanitizeDLQHeaderValue(errorString(cause)); errMsg != "" {
		hdr[HeaderDLQError] = []string{errMsg}
	}

	dlqMsg := &nats.Msg{
		Subject: s.endpoint.dlqSubject,
		Data:    append([]byte(nil), s.msg.Data()...),
		Header:  hdr,
	}

	var pubOpts []jetstream.PublishOpt
	if s.endpoint.dlqStream != "" {
		pubOpts = append(pubOpts, jetstream.WithExpectStream(s.endpoint.dlqStream))
	}

	_, err := s.js.PublishMsg(dlqCtx, dlqMsg, pubOpts...)
	return err
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func sanitizeDLQHeaderValue(s string) string {
	s = strings.ReplaceAll(s, "\x00", "")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

// parseForwardHeaders builds the case-insensitive header allowlist from the
// forwardHeaders URI option.
func parseForwardHeaders(value string) map[string]bool {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	allow := make(map[string]bool)
	for _, name := range strings.Split(value, ",") {
		if name = strings.TrimSpace(name); name != "" {
			allow[strings.ToLower(name)] = true
		}
	}
	if len(allow) == 0 {
		return nil
	}
	return allow
}

// parseDurationOption parses either a Go duration string ("500ms", "30s") or a
// bare non-negative integer interpreted as milliseconds.
func parseDurationOption(u *url.URL, key string, def time.Duration) (time.Duration, error) {
	v := strings.TrimSpace(gocamel.GetConfigValue(u, key))
	if v == "" {
		return def, nil
	}
	if ms, err := strconv.ParseInt(v, 10, 64); err == nil {
		if ms < 0 {
			return 0, fmt.Errorf("nats: %s must not be negative, got %q", key, v)
		}
		return time.Duration(ms) * time.Millisecond, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("nats: invalid %s %q: must be milliseconds or a Go duration", key, v)
	}
	if d < 0 {
		return 0, fmt.Errorf("nats: %s must not be negative, got %q", key, v)
	}
	return d, nil
}

func parseAckPolicy(v string) (AckPolicy, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", string(AckPolicyAuto):
		return AckPolicyAuto, nil
	case string(AckPolicyManual):
		return AckPolicyManual, nil
	default:
		return "", fmt.Errorf("nats: invalid ackPolicy %q (expected auto or manual)", v)
	}
}

func parseDeliverPolicy(v string) (jetstream.DeliverPolicy, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "all":
		return jetstream.DeliverAllPolicy, nil
	case "last":
		return jetstream.DeliverLastPolicy, nil
	case "new":
		return jetstream.DeliverNewPolicy, nil
	case "lastpersubject", "last_per_subject":
		return jetstream.DeliverLastPerSubjectPolicy, nil
	default:
		return 0, fmt.Errorf("nats: invalid deliverPolicy %q (expected all, last, new, or lastPerSubject)", v)
	}
}

func validateNATSSubject(subject string, allowWildcards bool) error {
	if subject == "" {
		return errors.New("subject cannot be empty")
	}
	for i := 0; i < len(subject); i++ {
		c := subject[i]
		if c <= 0x20 || c == 0x7f {
			return fmt.Errorf("subject %q contains whitespace or control characters", subject)
		}
	}
	tokens := strings.Split(subject, ".")
	for i, tok := range tokens {
		if tok == "" {
			return fmt.Errorf("subject %q contains an empty token", subject)
		}
		if !allowWildcards && (tok == "*" || tok == ">") {
			return fmt.Errorf("subject %q must not contain wildcards", subject)
		}
		if tok == ">" && i != len(tokens)-1 {
			return fmt.Errorf("subject %q has '>' wildcard before final token", subject)
		}
	}
	return nil
}

func validateNATSName(kind, name string) error {
	if name == "" {
		return nil
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c <= 0x20 || c == 0x7f || c == '.' || c == '*' || c == '>' || c == '/' || c == '\\' {
			return fmt.Errorf("nats: invalid %s %q: contains forbidden character", kind, name)
		}
	}
	return nil
}

func isValidNATSHeaderKey(key string) bool {
	if key == "" {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if c <= 0x20 || c == 0x7f || c == ':' {
			return false
		}
	}
	return true
}

func hasHeaderControlChars(v string) bool {
	for i := 0; i < len(v); i++ {
		if v[i] == '\r' || v[i] == '\n' || v[i] == '\x00' {
			return true
		}
	}
	return false
}

// buildOutboundHeaders copies allowed exchange headers to a NATS header map,
// preserving exact wire key casing (e.g. "traceparent", "X-Siroq-TTL") and
// rejecting CR/LF/NUL injection.
func buildOutboundHeaders(exchange *gocamel.Exchange, allowlist map[string]bool) (nats.Header, error) {
	headers := exchange.In.GetHeaders()
	if len(headers) == 0 {
		return nil, nil
	}
	var out nats.Header
	for name, value := range headers {
		if gocamel.IsCamelHeader(name) {
			continue
		}
		lower := strings.ToLower(name)
		if sensitiveOutboundHeaders[lower] || reservedNATSHeaders[lower] {
			continue
		}
		if allowlist != nil && !allowlist[lower] {
			continue
		}
		if !isValidNATSHeaderKey(name) {
			return nil, fmt.Errorf("nats: invalid outbound header name %q", name)
		}
		var vals []string
		switch v := value.(type) {
		case []string:
			vals = make([]string, 0, len(v))
			for _, item := range v {
				if hasHeaderControlChars(item) {
					return nil, fmt.Errorf("nats: outbound header %q contains forbidden control characters", name)
				}
				vals = append(vals, item)
			}
		default:
			str := gocamel.FormatValue(value)
			if hasHeaderControlChars(str) {
				return nil, fmt.Errorf("nats: outbound header %q contains forbidden control characters", name)
			}
			vals = []string{str}
		}
		if len(vals) == 0 {
			continue
		}
		if out == nil {
			out = make(nats.Header)
		}
		// Write directly into the map so exact casing (traceparent, X-Siroq-TTL)
		// is preserved on the wire instead of MIME-canonicalized.
		out[name] = vals
	}
	return out, nil
}

// copyInboundHeaders propagates NATS headers onto the Exchange In message while
// filtering out internal Camel* headers so external publishers cannot forge
// component directives.
func copyInboundHeaders(exchange *gocamel.Exchange, hdr nats.Header) {
	for k, vals := range hdr {
		if len(vals) == 0 || gocamel.IsCamelHeader(k) {
			continue
		}
		if len(vals) == 1 {
			exchange.In.SetHeader(k, vals[0])
		} else {
			cp := make([]string, len(vals))
			copy(cp, vals)
			exchange.In.SetHeader(k, cp)
		}
	}
}

func (e *NATSEndpoint) effectiveDurable() string {
	if e.durable != "" {
		return e.durable
	}
	return e.queueGroup
}

func (e *NATSEndpoint) effectivePrefetch() int {
	if e.prefetch > 0 {
		return e.prefetch
	}
	return defaultPrefetch
}

func (e *NATSEndpoint) buildConsumerConfig() jetstream.ConsumerConfig {
	cfg := jetstream.ConsumerConfig{
		AckPolicy:     jetstream.AckExplicitPolicy,
		DeliverPolicy: e.deliverPolicy,
	}
	if durable := e.effectiveDurable(); durable != "" {
		cfg.Durable = durable
	}
	if e.subject != "" {
		cfg.FilterSubject = e.subject
	}
	if e.ackWait > 0 {
		cfg.AckWait = e.ackWait
	}
	if e.maxDeliver != 0 {
		cfg.MaxDeliver = e.maxDeliver
	}
	if e.maxAckPending != 0 {
		cfg.MaxAckPending = e.maxAckPending
	}
	return cfg
}

func (p *NATSProducer) sendJetStream(exchange *gocamel.Exchange, conn *nats.Conn, subject string, payload []byte, hdr nats.Header) error {
	js, err := jetstream.New(conn)
	if err != nil {
		return fmt.Errorf("nats jetstream init failed: %w", err)
	}

	pubCtx := exchange.Context
	if pubCtx == nil {
		pubCtx = context.Background()
	}
	var cancel context.CancelFunc
	if _, hasDeadline := pubCtx.Deadline(); !hasDeadline {
		timeout := p.endpoint.publishTimeout
		if timeout <= 0 {
			timeout = defaultPublishTimeout
		}
		pubCtx, cancel = context.WithTimeout(pubCtx, timeout)
		defer cancel()
	}

	var pubOpts []jetstream.PublishOpt
	if p.endpoint.stream != "" {
		pubOpts = append(pubOpts, jetstream.WithExpectStream(p.endpoint.stream))
	}

	msgID := p.resolveMsgID(exchange)
	if msgID != "" {
		if hasHeaderControlChars(msgID) {
			return fmt.Errorf("nats jetstream: message ID contains forbidden control characters")
		}
		pubOpts = append(pubOpts, jetstream.WithMsgID(msgID))
	}

	msg := &nats.Msg{
		Subject: subject,
		Data:    payload,
		Header:  hdr,
	}

	ack, err := js.PublishMsg(pubCtx, msg, pubOpts...)
	if err != nil {
		return fmt.Errorf("nats jetstream publish error on subject %q: %w", subject, err)
	}

	exchange.In.SetHeader(CamelNATSStream, ack.Stream)
	exchange.In.SetHeader(CamelNATSStreamSequence, ack.Sequence)
	exchange.In.SetHeader(CamelNATSDuplicate, ack.Duplicate)
	if msgID != "" {
		exchange.In.SetHeader(CamelNATSMessageID, msgID)
	}
	return nil
}

func (p *NATSProducer) resolveMsgID(exchange *gocamel.Exchange) string {
	if p.endpoint.msgIdHeader != "" {
		if v, ok := exchange.In.GetHeader(p.endpoint.msgIdHeader); ok && v != nil {
			if s := strings.TrimSpace(gocamel.FormatValue(v)); s != "" {
				return s
			}
		}
	}
	if id, ok := exchange.GetHeaderAsString(CamelNATSMessageID); ok && strings.TrimSpace(id) != "" {
		return strings.TrimSpace(id)
	}
	return ""
}

func (c *NATSConsumer) jsIterator() jetstream.MessagesContext {
	c.subLock.Lock()
	defer c.subLock.Unlock()
	return c.jsIter
}

func (c *NATSConsumer) setJSIterator(iter jetstream.MessagesContext) {
	c.subLock.Lock()
	c.jsIter = iter
	c.subLock.Unlock()
}

func (c *NATSConsumer) attachJetStream(ctx context.Context, conn *nats.Conn) (jetstream.JetStream, jetstream.MessagesContext, error) {
	js, err := jetstream.New(conn)
	if err != nil {
		return nil, nil, fmt.Errorf("nats jetstream init failed: %w", err)
	}

	streamName := c.endpoint.stream
	if streamName == "" {
		streamName, err = js.StreamNameBySubject(ctx, c.endpoint.subject)
		if err != nil {
			return nil, nil, fmt.Errorf("nats jetstream: resolve stream for subject %q: %w", c.endpoint.subject, err)
		}
	}

	cfg := c.endpoint.buildConsumerConfig()
	jsConsumer, err := js.CreateOrUpdateConsumer(ctx, streamName, cfg)
	if err != nil {
		return nil, nil, fmt.Errorf("nats jetstream: create/update consumer on stream %q: %w", streamName, err)
	}

	iter, err := jsConsumer.Messages(jetstream.PullMaxMessages(c.endpoint.effectivePrefetch()))
	if err != nil {
		return nil, nil, fmt.Errorf("nats jetstream: start consumer iterator on stream %q: %w", streamName, err)
	}
	return js, iter, nil
}

func (c *NATSConsumer) runJetStream(execCtx, pullCtx context.Context, js jetstream.JetStream) {
	defer c.wg.Done()
	defer func() {
		if iter := c.jsIterator(); iter != nil {
			iter.Stop()
		}
	}()

	failures := 0
	for pullCtx.Err() == nil {
		iter := c.jsIterator()
		if iter == nil {
			return
		}
		msg, err := iter.Next(jetstream.NextContext(pullCtx))
		if err != nil {
			if pullCtx.Err() != nil {
				return
			}
			delay := retryDelay(failures)
			failures++
			gocamel.LogWarn("nats jetstream receive failed; retrying",
				"uri", c.endpoint.URI(),
				"retry_in", delay,
				"error", err,
			)
			if !waitForRetry(pullCtx, delay) {
				return
			}
			newJS, resubErr := c.resubscribeJetStream(pullCtx)
			if resubErr != nil {
				gocamel.LogWarn("nats jetstream resubscription failed; retrying",
					"uri", c.endpoint.URI(),
					"error", resubErr,
				)
				continue
			}
			js = newJS
			continue
		}
		failures = 0

		c.processJetStreamMessage(execCtx, js, msg)
	}
}

func (c *NATSConsumer) processJetStreamMessage(execCtx context.Context, js jetstream.JetStream, msg jetstream.Msg) {
	exchange := gocamel.NewExchange(execCtx)
	exchange.In.SetBody(append([]byte(nil), msg.Data()...))
	copyInboundHeaders(exchange, msg.Headers())
	exchange.In.SetHeader(CamelNATSSubject, msg.Subject())
	if reply := msg.Reply(); reply != "" {
		exchange.In.SetHeader(CamelNATSReplyTo, reply)
	}
	if msgID := msg.Headers().Get(jetstream.MsgIDHeader); msgID != "" {
		exchange.In.SetHeader(CamelNATSMessageID, msgID)
	}

	meta, metaErr := msg.Metadata()
	if metaErr == nil && meta != nil {
		exchange.In.SetHeader(CamelNATSStream, meta.Stream)
		exchange.In.SetHeader(CamelNATSConsumer, meta.Consumer)
		exchange.In.SetHeader(CamelNATSStreamSequence, meta.Sequence.Stream)
		exchange.In.SetHeader(CamelNATSConsumerSequence, meta.Sequence.Consumer)
		exchange.In.SetHeader(CamelNATSNumDelivered, meta.NumDelivered)
		exchange.In.SetHeader(CamelNATSNumPending, meta.NumPending)
		exchange.In.SetHeader(CamelNATSTimestamp, meta.Timestamp)
	}

	ackHandle := newJetStreamAck(msg)
	exchange.SetProperty(CamelNATSJetStreamAck, JetStreamAck(ackHandle))

	if c.endpoint.ackPolicy == AckPolicyAuto {
		exchange.AddSynchronization(&jetStreamSync{
			endpoint: c.endpoint,
			js:       js,
			msg:      msg,
			meta:     meta,
			ack:      ackHandle,
			ctx:      execCtx,
		})
	}

	if err := gocamel.CompleteExchange(exchange, gocamel.ProcessSafely(c.processor, exchange)); err != nil {
		gocamel.LogError("nats jetstream consumer processing error",
			"uri", c.endpoint.URI(),
			"subject", msg.Subject(),
			"error", err,
			"exchange_id", exchange.ID,
		)
	}
}

func (c *NATSConsumer) resubscribeJetStream(ctx context.Context) (jetstream.JetStream, error) {
	if old := c.jsIterator(); old != nil {
		old.Stop()
	}

	conn, err := c.endpoint.liveConn(ctx)
	if err != nil {
		return nil, err
	}
	js, iter, err := c.attachJetStream(ctx, conn)
	if err != nil {
		return nil, err
	}
	c.setJSIterator(iter)
	return js, nil
}
