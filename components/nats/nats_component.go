package nats

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	gocamel "github.com/tranchida/gocamel"
)

// NATS Component constants
const (
	CamelNATSSubject = "CamelNATSSubject"
)

// NATSComponent represents the Camel NATS component. It supports both Core NATS
// ("nats:") and NATS JetStream ("nats-js:" or "nats:?jetstream=true").
type NATSComponent struct {
	mu               sync.RWMutex // Protects defaultServers, defaultConn and dialOpts.
	defaultJetStream bool
	defaultServers   string
	defaultConn      *nats.Conn
	dialOpts         []nats.Option
}

// NewNATSComponent creates a new NATSComponent instance.
// Register it under both "nats" and "nats-js" to support Core NATS and
// JetStream schemes with shared defaults.
func NewNATSComponent() *NATSComponent {
	return &NATSComponent{}
}

// NewJetStreamComponent creates a NATSComponent that enables JetStream by
// default regardless of the scheme name it is registered under.
func NewJetStreamComponent() *NATSComponent {
	return &NATSComponent{defaultJetStream: true}
}

// SetDefaultServers sets the fallback NATS server URL(s) used when an endpoint
// URI does not specify the servers option.
func (c *NATSComponent) SetDefaultServers(servers string) *NATSComponent {
	c.mu.Lock()
	c.defaultServers = servers
	c.mu.Unlock()
	return c
}

// SetDefaultConn configures an externally managed *nats.Conn reused by
// endpoints that do not specify custom servers or credentials. The component
// never closes an externally supplied connection.
func (c *NATSComponent) SetDefaultConn(conn *nats.Conn) *NATSComponent {
	c.mu.Lock()
	c.defaultConn = conn
	c.mu.Unlock()
	return c
}

// SetDialOptions configures additional nats.Option values (TLS, NKey, JWT,
// credentials, reconnect policies) applied when opening new connections.
func (c *NATSComponent) SetDialOptions(opts ...nats.Option) *NATSComponent {
	c.mu.Lock()
	c.dialOpts = append([]nats.Option(nil), opts...)
	c.mu.Unlock()
	return c
}

// CreateEndpoint creates a new NATSEndpoint from a URI.
// Example URIs:
//
//	nats://orders?servers=nats://localhost:4222
//	nats:orders?queueGroup=workers
//	nats-js:siroq.msg.orders.ingest?stream=SIROQ_MSG&durable=orders-worker&maxDeliver=3&nakDelay=100ms&dlqSubject=siroq.dlq.orders.ingest
//	nats-js:siroq.msg.orders.>?stream=SIROQ_MSG&durable=orders-all
//	nats://orders?jetstream=true&stream=ORDERS&durable=worker
//
// Options:
//
//	subject             Default subject (otherwise taken from host+path or opaque)
//	servers             Comma-separated NATS server URLs (default: component default or nats.DefaultURL)
//	token               Optional NATS authentication token (masked in URI() and logs)
//	queueGroup          Core NATS queue group; in JetStream Pull mode, alias for durable when durable is unset
//	jetstream           true to enable JetStream on "nats:" URIs (always true for "nats-js:")
//	stream              JetStream stream name (Consumer: auto-resolved if empty; Producer: WithExpectStream)
//	durable             JetStream durable Pull consumer name
//	ackPolicy           auto (default, settled via UnitOfWork) or manual (via GetJetStreamAck)
//	doubleAck           true to use DoubleAck when settling automatically (default: false)
//	maxDeliver          Maximum JetStream delivery attempts (>0; 0 keeps server default -1)
//	ackWait             JetStream AckWait duration or ms (0 keeps server default 30s)
//	nakDelay            Delay for NakWithDelay on transient failure (0 = immediate Nak)
//	maxAckPending       Maximum unacknowledged in-flight messages on the consumer
//	prefetch            Client pull buffer size (PullMaxMessages, default: 1)
//	deliverPolicy       all (default), last, new, or lastPerSubject
//	msgIdHeader         Exchange header mapped to Nats-Msg-Id for JetStream deduplication
//	dlqSubject          JetStream subject to publish failed messages after maxDeliver (requires maxDeliver > 0)
//	dlqStream           Optional expected stream name for DLQ publishing
//	publishTimeout      Timeout for synchronous JetStream publishes when Exchange.Context has no deadline (default: 5s)
//	forwardHeaders      Comma-separated allowlist of outbound exchange headers
//	allowHeaderOverride true to let CamelNATSSubject override the configured subject (default: false)
func (c *NATSComponent) CreateEndpoint(uri string) (gocamel.Endpoint, error) {
	u, err := gocamel.ParseURI(uri)
	if err != nil {
		return nil, fmt.Errorf("invalid NATS URI: %w", err)
	}

	c.mu.RLock()
	defaultServers := c.defaultServers
	defaultConn := c.defaultConn
	dialOpts := append([]nats.Option(nil), c.dialOpts...)
	defaultJS := c.defaultJetStream
	c.mu.RUnlock()

	// Subject identification: host + path (trimming leading '/' when host is
	// empty), then opaque (supports NATS wildcards '*' and '>' without URL
	// host validation errors), then explicit ?subject= parameter.
	subject := u.Host + u.Path
	if u.Host == "" && strings.HasPrefix(u.Path, "/") {
		subject = strings.TrimPrefix(u.Path, "/")
	}
	if subject == "" {
		subject = u.Opaque
	}
	if subject == "" {
		subject = gocamel.GetConfigValue(u, "subject")
	}
	if subject != "" {
		if err := validateNATSSubject(subject, true); err != nil {
			return nil, fmt.Errorf("nats: invalid subject: %w", err)
		}
	}

	isJSScheme := defaultJS || strings.EqualFold(u.Scheme, "nats-js")
	jsEnabled := isJSScheme
	if v := gocamel.GetConfigValue(u, "jetstream"); v != "" {
		b, parseErr := strconv.ParseBool(v)
		if parseErr != nil {
			return nil, fmt.Errorf("nats: invalid jetstream value %q: %w", v, parseErr)
		}
		if isJSScheme && !b {
			return nil, fmt.Errorf("nats: jetstream=false is not allowed with %s scheme", u.Scheme)
		}
		jsEnabled = b
	}

	servers := gocamel.GetConfigValue(u, "servers")
	token := gocamel.GetConfigValue(u, "token")
	var externalConn *nats.Conn
	if servers == "" && token == "" && defaultConn != nil {
		externalConn = defaultConn
	}
	if servers == "" {
		if defaultServers != "" {
			servers = defaultServers
		} else {
			servers = nats.DefaultURL // "nats://127.0.0.1:4222"
		}
	}

	allowHeaderOverride := false
	if v := gocamel.GetConfigValue(u, "allowHeaderOverride"); v != "" {
		b, parseErr := strconv.ParseBool(v)
		if parseErr != nil {
			return nil, fmt.Errorf("nats: invalid allowHeaderOverride value %q: %w", v, parseErr)
		}
		allowHeaderOverride = b
	}

	queueGroup := gocamel.GetConfigValue(u, "queueGroup")
	stream := gocamel.GetConfigValue(u, "stream")
	durable := gocamel.GetConfigValue(u, "durable")
	msgIdHeader := gocamel.GetConfigValue(u, "msgIdHeader")
	dlqSubject := gocamel.GetConfigValue(u, "dlqSubject")
	dlqStream := gocamel.GetConfigValue(u, "dlqStream")

	ackPolicy, err := parseAckPolicy(gocamel.GetConfigValue(u, "ackPolicy"))
	if err != nil {
		return nil, err
	}
	deliverPolicy, err := parseDeliverPolicy(gocamel.GetConfigValue(u, "deliverPolicy"))
	if err != nil {
		return nil, err
	}

	doubleAck := false
	if v := gocamel.GetConfigValue(u, "doubleAck"); v != "" {
		b, parseErr := strconv.ParseBool(v)
		if parseErr != nil {
			return nil, fmt.Errorf("nats: invalid doubleAck value %q: %w", v, parseErr)
		}
		doubleAck = b
	}

	maxDeliver := 0
	if v := gocamel.GetConfigValue(u, "maxDeliver"); v != "" {
		n, parseErr := strconv.Atoi(v)
		if parseErr != nil || n < -1 {
			return nil, fmt.Errorf("nats: invalid maxDeliver %q: must be an integer >= -1", v)
		}
		maxDeliver = n
	}

	maxAckPending := 0
	if v := gocamel.GetConfigValue(u, "maxAckPending"); v != "" {
		n, parseErr := strconv.Atoi(v)
		if parseErr != nil || n < -1 {
			return nil, fmt.Errorf("nats: invalid maxAckPending %q: must be an integer >= -1", v)
		}
		maxAckPending = n
	}

	prefetch := defaultPrefetch
	if v := gocamel.GetConfigValue(u, "prefetch"); v != "" {
		n, parseErr := strconv.Atoi(v)
		if parseErr != nil || n <= 0 {
			return nil, fmt.Errorf("nats: invalid prefetch %q: must be a positive integer", v)
		}
		prefetch = n
	}

	ackWait, err := parseDurationOption(u, "ackWait", 0)
	if err != nil {
		return nil, err
	}
	nakDelay, err := parseDurationOption(u, "nakDelay", 0)
	if err != nil {
		return nil, err
	}
	publishTimeout, err := parseDurationOption(u, "publishTimeout", defaultPublishTimeout)
	if err != nil {
		return nil, err
	}
	if publishTimeout <= 0 {
		return nil, fmt.Errorf("nats: publishTimeout must be positive")
	}

	if err := validateNATSName("stream", stream); err != nil {
		return nil, err
	}
	if err := validateNATSName("durable", durable); err != nil {
		return nil, err
	}
	if err := validateNATSName("dlqStream", dlqStream); err != nil {
		return nil, err
	}
	if jsEnabled {
		if err := validateNATSName("queueGroup", queueGroup); err != nil {
			return nil, err
		}
		if durable != "" && queueGroup != "" && durable != queueGroup {
			return nil, fmt.Errorf("nats jetstream: durable (%q) and queueGroup (%q) cannot differ; pull consumers load-balance by sharing the same durable name", durable, queueGroup)
		}
		if dlqSubject != "" {
			if err := validateNATSSubject(dlqSubject, false); err != nil {
				return nil, fmt.Errorf("nats jetstream: invalid dlqSubject: %w", err)
			}
			if maxDeliver <= 0 {
				return nil, fmt.Errorf("nats jetstream: dlqSubject %q requires maxDeliver > 0", dlqSubject)
			}
		}
	}

	return &NATSEndpoint{
		uri:                 uri,
		servers:             servers,
		token:               token,
		subject:             subject,
		queueGroup:          queueGroup,
		allowHeaderOverride: allowHeaderOverride,
		forwardHeaders:      parseForwardHeaders(gocamel.GetConfigValue(u, "forwardHeaders")),
		jetstream:           jsEnabled,
		stream:              stream,
		durable:             durable,
		ackPolicy:           ackPolicy,
		doubleAck:           doubleAck,
		maxDeliver:          maxDeliver,
		ackWait:             ackWait,
		nakDelay:            nakDelay,
		maxAckPending:       maxAckPending,
		prefetch:            prefetch,
		deliverPolicy:       deliverPolicy,
		msgIdHeader:         msgIdHeader,
		dlqSubject:          dlqSubject,
		dlqStream:           dlqStream,
		publishTimeout:      publishTimeout,
		externalConn:        externalConn,
		dialOpts:            dialOpts,
	}, nil
}

// NATSEndpoint represents a NATS (Core or JetStream) endpoint.
type NATSEndpoint struct {
	uri                 string
	servers             string
	token               string
	subject             string
	queueGroup          string
	allowHeaderOverride bool // opt-in: the CamelNATSSubject header may override the subject
	forwardHeaders      map[string]bool

	// JetStream configuration
	jetstream      bool
	stream         string
	durable        string
	ackPolicy      AckPolicy
	doubleAck      bool
	maxDeliver     int
	ackWait        time.Duration
	nakDelay       time.Duration
	maxAckPending  int
	prefetch       int
	deliverPolicy  jetstream.DeliverPolicy
	msgIdHeader    string
	dlqSubject     string
	dlqStream      string
	publishTimeout time.Duration

	externalConn *nats.Conn    // externally owned; never closed by closeConn
	dialOpts     []nats.Option // optional dial options from NATSComponent

	conn      *nats.Conn
	connUsers int
	consumer  *NATSConsumer
	mu        sync.Mutex // Protects conn, connUsers and consumer.
}

// closeConn decrements the active user count and closes the endpoint's shared
// internally-managed NATS connection when the last user releases it.
func (e *NATSEndpoint) closeConn() {
	e.mu.Lock()
	if e.connUsers > 0 {
		e.connUsers--
	}
	if e.externalConn != nil || e.connUsers > 0 || e.conn == nil {
		e.mu.Unlock()
		return
	}
	conn := e.conn
	e.conn = nil
	e.mu.Unlock()

	conn.Close()
}

// flushConn flushes pending outbound NATS frames (such as final JetStream
// Ack/Nak/Term messages) before closing the connection.
func (e *NATSEndpoint) flushConn(timeout time.Duration) {
	e.mu.Lock()
	conn := e.externalConn
	if conn == nil {
		conn = e.conn
	}
	e.mu.Unlock()
	if conn != nil && !conn.IsClosed() {
		_ = conn.FlushTimeout(timeout)
	}
}

func (e *NATSEndpoint) connectOptions() []nats.Option {
	opts := make([]nats.Option, 0, len(e.dialOpts)+1)
	opts = append(opts, e.dialOpts...)
	if e.token != "" {
		opts = append(opts, nats.Token(e.token))
	}
	return opts
}

// acquireConn returns the shared live NATS connection or connects outside e.mu
// so slow or stalled brokers never block Send, Stop, or concurrent callers.
func (e *NATSEndpoint) acquireConn(ctx context.Context) (*nats.Conn, error) {
	if e.externalConn != nil {
		if e.externalConn.IsClosed() {
			return nil, errors.New("nats: externally managed connection is closed")
		}
		e.mu.Lock()
		e.connUsers++
		e.mu.Unlock()
		return e.externalConn, nil
	}

	e.mu.Lock()
	if conn := e.conn; conn != nil && !conn.IsClosed() {
		e.connUsers++
		e.mu.Unlock()
		return conn, nil
	}
	e.mu.Unlock()

	newConn, err := connectNATS(ctx, e.servers, e.connectOptions()...)
	if err != nil {
		return nil, err
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.conn != nil && !e.conn.IsClosed() {
		// Another caller established a shared connection concurrently.
		newConn.Close()
		e.connUsers++
		return e.conn, nil
	}
	e.conn = newConn
	e.connUsers++
	return newConn, nil
}

// liveConn returns the endpoint's shared connection, replacing it when it is
// closed: the client library gives up reconnecting after an outage of about
// two minutes. The connection is established outside the endpoint lock so that
// a slow broker does not block the other users or Stop.
func (e *NATSEndpoint) liveConn(ctx context.Context) (*nats.Conn, error) {
	if e.externalConn != nil {
		if e.externalConn.IsClosed() {
			return nil, errors.New("nats: externally managed connection is closed")
		}
		return e.externalConn, nil
	}

	e.mu.Lock()
	conn := e.conn
	e.mu.Unlock()
	if conn != nil && !conn.IsClosed() {
		return conn, nil
	}

	newConn, err := connectNATS(ctx, e.servers, e.connectOptions()...)
	if err != nil {
		return nil, fmt.Errorf("nats reconnect failed: %w", err)
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.connUsers == 0 {
		newConn.Close()
		return nil, errors.New("nats endpoint has no active users")
	}
	if e.conn != nil && e.conn != conn && !e.conn.IsClosed() {
		// Another user reconnected concurrently: share its connection.
		newConn.Close()
		return e.conn, nil
	}
	e.conn = newConn
	return newConn, nil
}

// contextDialer bridges nats.CustomDialer to net.Dialer.DialContext and tracks
// dialed sockets so an in-progress NATS handshake can be aborted if ctx ends.
// Once initial connect succeeds, complete() detaches ctx and clears conns so
// subsequent nats.go reconnect dials use context.Background() (bounded by
// dialer.Timeout) and do not accumulate sockets.
type contextDialer struct {
	ctx    context.Context
	dialer net.Dialer

	mu        sync.Mutex
	completed bool
	aborted   bool
	conns     []net.Conn
}

func (d *contextDialer) Dial(network, address string) (net.Conn, error) {
	d.mu.Lock()
	completed := d.completed
	aborted := d.aborted
	d.mu.Unlock()

	if aborted {
		if err := d.ctx.Err(); err != nil {
			return nil, err
		}
		return nil, context.Canceled
	}

	dialCtx := d.ctx
	if completed {
		dialCtx = context.Background()
	}

	conn, err := d.dialer.DialContext(dialCtx, network, address)
	if err != nil {
		return nil, err
	}

	if completed {
		return conn, nil
	}

	d.mu.Lock()
	if d.aborted || (!d.completed && d.ctx.Err() != nil) {
		d.mu.Unlock()
		_ = conn.Close()
		if err := d.ctx.Err(); err != nil {
			return nil, err
		}
		return nil, context.Canceled
	}
	if !d.completed {
		d.conns = append(d.conns, conn)
	}
	d.mu.Unlock()
	return conn, nil
}

func (d *contextDialer) complete() {
	d.mu.Lock()
	d.completed = true
	d.conns = nil
	d.mu.Unlock()
}

func (d *contextDialer) abort() {
	d.mu.Lock()
	if d.completed {
		d.mu.Unlock()
		return
	}
	d.aborted = true
	conns := d.conns
	d.conns = nil
	d.mu.Unlock()
	for _, conn := range conns {
		_ = conn.Close()
	}
}

func connectNATS(ctx context.Context, servers string, extraOpts ...nats.Option) (*nats.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dialer := &contextDialer{
		ctx:    ctx,
		dialer: net.Dialer{Timeout: nats.DefaultTimeout},
	}
	stopAbort := context.AfterFunc(ctx, dialer.abort)
	opts := make([]nats.Option, 0, len(extraOpts)+1)
	opts = append(opts, extraOpts...)
	opts = append(opts, nats.SetCustomDialer(dialer))
	conn, err := nats.Connect(servers, opts...)
	if !stopAbort() || ctx.Err() != nil {
		dialer.abort()
		if conn != nil {
			conn.Close()
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ctx.Err(), err)
		}
		return nil, ctx.Err()
	}
	if err != nil {
		dialer.abort()
		return nil, err
	}
	dialer.complete()
	return conn, nil
}

// URI returns the endpoint URI with sensitive parameters masked, including
// user:pass@ and token@ credentials embedded in the servers query parameter.
func (e *NATSEndpoint) URI() string {
	return redactNATSURI(e.uri)
}

var natsServersQueryEscaper = strings.NewReplacer(
	"&", "%26",
	";", "%3B",
	"+", "%2B",
	"#", "%23",
	" ", "%20",
)

func redactNATSURI(rawURI string) string {
	redacted := gocamel.RedactURI(rawURI)
	u, err := url.Parse(redacted)
	if err != nil {
		rest, fragment, hasFragment := strings.Cut(redacted, "#")
		base, query, hasQuery := strings.Cut(rest, "?")
		if !hasQuery {
			return redacted
		}
		if maskedQuery, changed := redactRawServersQuery(query); changed {
			out := base + "?" + maskedQuery
			if hasFragment {
				out += "#" + fragment
			}
			return out
		}
		return redacted
	}
	changed := false
	if u.User != nil {
		if _, hasPass := u.User.Password(); !hasPass && u.User.Username() != "" {
			u.User = url.User("xxxxx")
			changed = true
		}
	}
	if maskedQuery, queryChanged := redactRawServersQuery(u.RawQuery); queryChanged {
		u.RawQuery = maskedQuery
		changed = true
	}
	if changed {
		return u.String()
	}
	return redacted
}

func redactRawServersQuery(rawQuery string) (string, bool) {
	if rawQuery == "" {
		return rawQuery, false
	}
	changed := false
	parts := strings.Split(rawQuery, "&")
	for i, part := range parts {
		subParts := strings.Split(part, ";")
		subChanged := false
		for j, sub := range subParts {
			name, val, hasEq := strings.Cut(sub, "=")
			if !hasEq || !strings.EqualFold(name, "servers") {
				continue
			}
			decoded := val
			if unescaped, err := url.QueryUnescape(val); err == nil {
				decoded = unescaped
			}
			if masked, ok := redactNATSServersList(decoded); ok {
				subParts[j] = name + "=" + natsServersQueryEscaper.Replace(masked)
				subChanged = true
			}
		}
		if subChanged {
			parts[i] = strings.Join(subParts, ";")
			changed = true
		}
	}
	if !changed {
		return rawQuery, false
	}
	return strings.Join(parts, "&"), true
}

func redactNATSServersList(servers string) (string, bool) {
	parts := strings.Split(servers, ",")
	changed := false
	for i, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		if masked, ok := redactNATSServerURL(trimmed); ok {
			leading := part[:len(part)-len(strings.TrimLeft(part, " \t"))]
			trailing := part[len(strings.TrimRight(part, " \t")):]
			parts[i] = leading + masked + trailing
			changed = true
		}
	}
	if !changed {
		return servers, false
	}
	return strings.Join(parts, ","), true
}

func redactNATSServerURL(raw string) (string, bool) {
	hasScheme := strings.Contains(raw, "://")
	parseTarget := raw
	if !hasScheme {
		parseTarget = "nats://" + raw
	}
	u, err := url.Parse(parseTarget)
	if err != nil {
		return redactUnparsedNATSServer(raw)
	}
	changed := false
	if u.User != nil {
		if _, hasPass := u.User.Password(); hasPass {
			u.User = url.UserPassword(u.User.Username(), "xxxxx")
			changed = true
		} else if u.User.Username() != "" {
			u.User = url.User("xxxxx")
			changed = true
		}
	}
	out := u.String()
	if !hasScheme {
		out = strings.TrimPrefix(out, "nats://")
	}
	if redacted := gocamel.RedactURI(out); redacted != out {
		out = redacted
		changed = true
	}
	if !changed {
		return raw, false
	}
	return out, true
}

func redactUnparsedNATSServer(raw string) (string, bool) {
	prefix := ""
	rest := raw
	if idx := strings.Index(raw, "://"); idx >= 0 {
		prefix = raw[:idx+3]
		rest = raw[idx+3:]
	}
	delim := strings.IndexAny(rest, "/?#")
	authority := rest
	if delim >= 0 {
		authority = rest[:delim]
	}
	at := strings.LastIndexByte(authority, '@')
	if at < 0 {
		return raw, false
	}
	userInfo := authority[:at]
	if colon := strings.IndexByte(userInfo, ':'); colon >= 0 {
		return prefix + userInfo[:colon+1] + "xxxxx" + rest[at:], true
	}
	if at > 0 {
		return prefix + "xxxxx" + rest[at:], true
	}
	return raw, false
}

// CreateProducer creates a NATSProducer.
func (e *NATSEndpoint) CreateProducer() (gocamel.Producer, error) {
	return &NATSProducer{endpoint: e}, nil
}

// CreateConsumer creates a NATSConsumer.
func (e *NATSEndpoint) CreateConsumer(processor gocamel.Processor) (gocamel.Consumer, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.consumer != nil {
		return nil, fmt.Errorf("multiple consumers for the same NATS endpoint are not allowed: %s", e.URI())
	}

	e.consumer = &NATSConsumer{
		endpoint:  e,
		processor: processor,
	}
	return e.consumer, nil
}

// lifecycleGate serializes Start and Stop transitions so a concurrent Stop
// cannot observe started=false and return while Start is still dialing or
// subscribing outside locks.
type lifecycleGate struct {
	mu         sync.Mutex
	transition chan struct{}
}

func (g *lifecycleGate) acquire() {
	for {
		g.mu.Lock()
		if g.transition != nil {
			done := g.transition
			g.mu.Unlock()
			<-done
			continue
		}
		g.transition = make(chan struct{})
		g.mu.Unlock()
		return
	}
}

func (g *lifecycleGate) release() {
	g.mu.Lock()
	close(g.transition)
	g.transition = nil
	g.mu.Unlock()
}

// NATSProducer publishes messages to NATS.
type NATSProducer struct {
	endpoint *NATSEndpoint
	gate     lifecycleGate
	mu       sync.Mutex
	started  bool
}

// Start starts the producer by opening a NATS connection.
func (p *NATSProducer) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	p.gate.acquire()
	defer p.gate.release()

	p.mu.Lock()
	if p.started {
		p.mu.Unlock()
		return nil
	}
	p.mu.Unlock()

	if _, err := p.endpoint.acquireConn(ctx); err != nil {
		return fmt.Errorf("nats producer connect failed: %w", err)
	}

	p.mu.Lock()
	p.started = true
	p.mu.Unlock()
	return nil
}

// Stop stops the producer by releasing its reference to the shared NATS connection.
func (p *NATSProducer) Stop() error {
	p.gate.acquire()
	defer p.gate.release()

	p.mu.Lock()
	if !p.started {
		p.mu.Unlock()
		return nil
	}
	p.started = false
	p.mu.Unlock()

	p.endpoint.closeConn()
	return nil
}

// Send publishes the exchange body to NATS.
func (p *NATSProducer) Send(exchange *gocamel.Exchange) error {
	p.mu.Lock()
	started := p.started
	p.mu.Unlock()
	if !started {
		return fmt.Errorf("nats producer is not started or connected")
	}

	// Determine NATS subject. The CamelNATSSubject header replaces the
	// configured subject wholesale, so it is honoured only when the endpoint
	// opts in with allowHeaderOverride=true. Enable it only where headers
	// cannot be influenced by untrusted input: any component that maps
	// external metadata onto headers would otherwise give an attacker control
	// of the publish target.
	subject := p.endpoint.subject
	if p.endpoint.allowHeaderOverride {
		if hSubject, ok := exchange.GetHeaderAsString(CamelNATSSubject); ok {
			// Lightweight validation: NATS subjects must be non-empty tokens
			// separated by dots and cannot contain spaces.
			if hSubject == "" || strings.Contains(hSubject, " ") {
				return fmt.Errorf("nats: invalid subject %q in CamelNATSSubject header: must be non-empty and contain no spaces", hSubject)
			}
			subject = hSubject
		}
	}

	if subject == "" {
		return fmt.Errorf("nats: subject is required to publish a message")
	}
	if err := validateNATSSubject(subject, false); err != nil {
		return fmt.Errorf("nats: invalid subject: %w", err)
	}

	payload, err := gocamel.PayloadBytes(exchange.In.GetBody())
	if err != nil {
		return fmt.Errorf("nats: %w", err)
	}
	hdr, err := buildOutboundHeaders(exchange, p.endpoint.forwardHeaders)
	if err != nil {
		return err
	}
	conn, err := p.endpoint.liveConn(exchange.Context)
	if err != nil {
		return fmt.Errorf("nats producer: %w", err)
	}

	if p.endpoint.jetstream {
		return p.sendJetStream(exchange, conn, subject, payload, hdr)
	}

	if len(hdr) > 0 {
		err = conn.PublishMsg(&nats.Msg{
			Subject: subject,
			Data:    payload,
			Header:  hdr,
		})
	} else {
		err = conn.Publish(subject, payload)
	}
	if err != nil {
		return fmt.Errorf("nats publish error on subject %q: %w", subject, err)
	}

	return nil
}

// Bounds of the backoff between attempts to recover from a receive error.
const (
	minRetryDelay = 100 * time.Millisecond
	maxRetryDelay = 5 * time.Second
)

// NATSConsumer subscribes to a NATS subject (Core NATS or JetStream).
type NATSConsumer struct {
	endpoint  *NATSEndpoint
	processor gocamel.Processor
	gate      lifecycleGate
	subLock   sync.Mutex // Protects sub and jsIter, replaced on resubscription.
	sub       *nats.Subscription
	jsIter    jetstream.MessagesContext
	mu        sync.Mutex // Protects started and cancel.
	started   bool
	cancel    context.CancelFunc
	wg        sync.WaitGroup
}

func (c *NATSConsumer) subscription() *nats.Subscription {
	c.subLock.Lock()
	defer c.subLock.Unlock()
	return c.sub
}

func (c *NATSConsumer) coreSubscribe(conn *nats.Conn) (*nats.Subscription, error) {
	if c.endpoint.queueGroup != "" {
		return conn.QueueSubscribeSync(c.endpoint.subject, c.endpoint.queueGroup)
	}
	return conn.SubscribeSync(c.endpoint.subject)
}

// Start opens NATS connection, subscribes to subject (Core or JetStream) and
// handles incoming messages.
func (c *NATSConsumer) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}

	c.gate.acquire()
	defer c.gate.release()

	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()

	if !c.endpoint.jetstream && c.endpoint.subject == "" {
		return fmt.Errorf("nats consumer: subject is required to subscribe")
	}
	if c.endpoint.jetstream && c.endpoint.stream == "" && c.endpoint.subject == "" {
		return fmt.Errorf("nats jetstream consumer: stream or subject is required to subscribe")
	}

	c.endpoint.mu.Lock()
	if c.endpoint.consumer != nil && c.endpoint.consumer != c {
		c.endpoint.mu.Unlock()
		return fmt.Errorf("multiple consumers for the same NATS endpoint are not allowed: %s", c.endpoint.URI())
	}
	c.endpoint.mu.Unlock()

	conn, err := c.endpoint.acquireConn(ctx)
	if err != nil {
		return fmt.Errorf("nats consumer connect failed: %w", err)
	}

	if c.endpoint.jetstream {
		js, iter, attachErr := c.attachJetStream(ctx, conn)
		if attachErr != nil {
			c.endpoint.closeConn()
			return attachErr
		}
		pullCtx, pullCancel := context.WithCancel(ctx)

		c.endpoint.mu.Lock()
		if c.endpoint.consumer != nil && c.endpoint.consumer != c {
			c.endpoint.mu.Unlock()
			pullCancel()
			iter.Stop()
			c.endpoint.closeConn()
			return fmt.Errorf("multiple consumers for the same NATS endpoint are not allowed: %s", c.endpoint.URI())
		}
		c.endpoint.consumer = c
		c.endpoint.mu.Unlock()

		c.setJSIterator(iter)
		c.mu.Lock()
		c.cancel = pullCancel
		c.started = true
		c.wg.Add(1)
		c.mu.Unlock()

		go c.runJetStream(ctx, pullCtx, js)
		return nil
	}

	sub, err := c.coreSubscribe(conn)
	if err != nil {
		c.endpoint.closeConn()
		return fmt.Errorf("nats subscription failed: %w", err)
	}

	runCtx, cancel := context.WithCancel(ctx)

	c.endpoint.mu.Lock()
	if c.endpoint.consumer != nil && c.endpoint.consumer != c {
		c.endpoint.mu.Unlock()
		cancel()
		_ = sub.Unsubscribe()
		c.endpoint.closeConn()
		return fmt.Errorf("multiple consumers for the same NATS endpoint are not allowed: %s", c.endpoint.URI())
	}
	c.endpoint.consumer = c
	c.endpoint.mu.Unlock()

	c.subLock.Lock()
	c.sub = sub
	c.subLock.Unlock()

	c.mu.Lock()
	c.cancel = cancel
	c.started = true
	c.wg.Add(1)
	c.mu.Unlock()

	go c.run(runCtx)

	return nil
}

// Stop unsubscribes, waits for in-flight exchanges and final acknowledgements
// to flush, and releases the endpoint's shared NATS connection.
func (c *NATSConsumer) Stop() error {
	c.gate.acquire()
	defer c.gate.release()

	c.mu.Lock()
	if !c.started {
		c.mu.Unlock()
		c.endpoint.mu.Lock()
		if c.endpoint.consumer == c {
			c.endpoint.consumer = nil
		}
		c.endpoint.mu.Unlock()
		return nil
	}
	cancel := c.cancel
	c.cancel = nil
	c.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	// Stop pulling/receiving new messages immediately while letting any
	// in-flight exchange finish processing and settle its UnitOfWork.
	if sub := c.subscription(); sub != nil {
		_ = sub.Unsubscribe()
	}
	if iter := c.jsIterator(); iter != nil {
		iter.Stop()
	}
	c.wg.Wait()

	// Ensure final JetStream Ack/Nak/Term frames leave the client buffer
	// before closing the underlying NATS connection.
	if c.endpoint.jetstream {
		c.endpoint.flushConn(defaultStopFlushWait)
	}
	c.endpoint.closeConn()

	c.subLock.Lock()
	c.sub = nil
	c.jsIter = nil
	c.subLock.Unlock()

	c.endpoint.mu.Lock()
	if c.endpoint.consumer == c {
		c.endpoint.consumer = nil
	}
	c.endpoint.mu.Unlock()

	c.mu.Lock()
	c.started = false
	c.mu.Unlock()
	return nil
}

func (c *NATSConsumer) run(ctx context.Context) {
	defer c.wg.Done()
	// A subscription created by a resubscription racing Stop is released here.
	defer func() {
		if sub := c.subscription(); sub != nil {
			_ = sub.Unsubscribe()
		}
	}()

	failures := 0
	for ctx.Err() == nil {
		// Fetch NATS message with timeout
		msg, err := c.subscription().NextMsg(nats.DefaultTimeout)
		if err != nil {
			if errors.Is(err, nats.ErrTimeout) {
				continue // loop and check context cancellation
			}
			if ctx.Err() != nil {
				return
			}
			// Connection closed, subscription invalidated, slow consumer...:
			// returning would leave the route started with no consumer.
			delay := retryDelay(failures)
			failures++
			gocamel.LogWarn("nats receive failed; retrying",
				"uri", c.endpoint.URI(), "retry_in", delay, "error", err)
			if !waitForRetry(ctx, delay) {
				return
			}
			if err := c.resubscribe(ctx); err != nil {
				gocamel.LogWarn("nats resubscription failed; retrying",
					"uri", c.endpoint.URI(), "error", err)
			}
			continue
		}
		failures = 0

		exchange := gocamel.NewExchange(ctx)
		exchange.In.SetBody(append([]byte(nil), msg.Data...))
		copyInboundHeaders(exchange, msg.Header)
		exchange.In.SetHeader(CamelNATSSubject, msg.Subject)
		if msg.Reply != "" {
			exchange.In.SetHeader(CamelNATSReplyTo, msg.Reply)
		}

		if err := gocamel.CompleteExchange(exchange, gocamel.ProcessSafely(c.processor, exchange)); err != nil {
			gocamel.LogError("nats consumer processing error",
				"uri", c.endpoint.URI(),
				"error", err,
				"exchange_id", exchange.ID,
			)
		}
	}
}

// resubscribe replaces an invalid subscription, reconnecting first when the
// shared connection is closed. A still-valid subscription is kept: the error
// was transient (e.g. slow consumer) and the next NextMsg may succeed.
func (c *NATSConsumer) resubscribe(ctx context.Context) error {
	if sub := c.subscription(); sub != nil && sub.IsValid() {
		return nil
	}

	conn, err := c.endpoint.liveConn(ctx)
	if err != nil {
		return err
	}
	sub, err := c.coreSubscribe(conn)
	if err != nil {
		return fmt.Errorf("nats subscription to %q failed: %w", c.endpoint.subject, err)
	}

	c.subLock.Lock()
	c.sub = sub
	c.subLock.Unlock()
	return nil
}

// retryDelay returns the exponential backoff before the given retry attempt.
func retryDelay(attempt int) time.Duration {
	delay := minRetryDelay
	for i := 0; i < attempt && delay < maxRetryDelay; i++ {
		delay *= 2
	}
	return min(delay, maxRetryDelay)
}

// waitForRetry sleeps for delay and reports false if ctx ended first.
func waitForRetry(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
