package nats

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	gocamel "github.com/tranchida/gocamel"
)

func runEmbeddedJetStreamServer(t *testing.T, extraOpts ...func(*server.Options)) *server.Server {
	t.Helper()
	opts := &server.Options{
		Host:      "127.0.0.1",
		Port:      -1,
		JetStream: true,
		StoreDir:  t.TempDir(),
	}
	for _, fn := range extraOpts {
		fn(opts)
	}
	ns, err := server.NewServer(opts)
	require.NoError(t, err)
	go ns.Start()
	require.True(t, ns.ReadyForConnections(5*time.Second), "embedded JetStream server did not become ready")
	t.Cleanup(func() {
		ns.Shutdown()
		ns.WaitForShutdown()
	})
	return ns
}

func mustCreateStream(t *testing.T, clientURL string, cfg jetstream.StreamConfig, natsOpts ...nats.Option) jetstream.JetStream {
	t.Helper()
	nc, err := nats.Connect(clientURL, natsOpts...)
	require.NoError(t, err)
	t.Cleanup(nc.Close)

	js, err := jetstream.New(nc)
	require.NoError(t, err)
	_, err = js.CreateOrUpdateStream(context.Background(), cfg)
	require.NoError(t, err)
	return js
}

func TestJetStream_EndpointValidationAndRedaction(t *testing.T) {
	comp := NewNATSComponent()

	validURIs := []string{
		"nats-js:siroq.msg.orders.ingest?stream=SIROQ_MSG&durable=worker",
		"nats-js:siroq.msg.orders.>?stream=SIROQ_MSG&durable=worker",
		"nats-js:siroq.msg.*.created?stream=SIROQ_MSG&queueGroup=workers",
		"nats-js://orders.ingest?stream=ORDERS&durable=d&queueGroup=d",
		"nats-js:///siroq.msg.orders.>?stream=SIROQ_MSG",
		"nats-js:?subject=siroq.msg.orders.>&stream=SIROQ_MSG",
		"nats://orders?jetstream=true&stream=ORDERS&ackPolicy=manual&ackWait=10s&nakDelay=200ms&maxDeliver=3&dlqSubject=orders.dlq",
		"nats://orders?jetstream=true&stream=ORDERS&deliverPolicy=lastPerSubject&prefetch=4&maxAckPending=100",
	}
	for _, uri := range validURIs {
		ep, err := comp.CreateEndpoint(uri)
		require.NoError(t, err, "expected valid URI: %s", uri)
		ne := ep.(*NATSEndpoint)
		assert.True(t, ne.jetstream, "expected jetstream=true for %s", uri)
	}

	invalidCases := []struct {
		name string
		uri  string
		want string
	}{
		{"nats-js with jetstream=false", "nats-js:orders?jetstream=false", "jetstream=false is not allowed"},
		{"invalid ackPolicy", "nats-js:orders?ackPolicy=none", "invalid ackPolicy"},
		{"invalid deliverPolicy", "nats-js:orders?deliverPolicy=bogus", "invalid deliverPolicy"},
		{"dlqSubject without maxDeliver", "nats-js:orders?stream=S&dlqSubject=orders.dlq", "requires maxDeliver > 0"},
		{"wildcard dlqSubject", "nats-js:orders?stream=S&maxDeliver=3&dlqSubject=orders.>", "must not contain wildcards"},
		{"conflicting durable and queueGroup", "nats-js:orders?stream=S&durable=a&queueGroup=b", "cannot differ"},
		{"negative ackWait", "nats-js:orders?ackWait=-1s", "must not be negative"},
		{"negative nakDelay", "nats-js:orders?nakDelay=-50", "must not be negative"},
		{"invalid maxDeliver", "nats-js:orders?maxDeliver=-2", "invalid maxDeliver"},
		{"invalid prefetch", "nats-js:orders?prefetch=0", "invalid prefetch"},
		{"invalid stream name", "nats-js:orders?stream=bad.name", "invalid stream"},
		{"invalid durable name", "nats-js:orders?durable=bad/name", "invalid durable"},
		{"empty subject token", "nats-js:orders..ingest", "empty token"},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := comp.CreateEndpoint(tc.uri)
			require.Error(t, err)
			assert.ErrorContains(t, err, tc.want)
		})
	}

	t.Run("NewJetStreamComponent defaults to JetStream on custom scheme", func(t *testing.T) {
		jsComp := NewJetStreamComponent()
		ep, err := jsComp.CreateEndpoint("customjs:orders.>?stream=ORDERS")
		require.NoError(t, err)
		ne := ep.(*NATSEndpoint)
		assert.True(t, ne.jetstream)
		assert.Equal(t, "orders.>", ne.subject)
	})

	t.Run("redacts credentials and token on nats-js opaque wildcard URI", func(t *testing.T) {
		ep, err := comp.CreateEndpoint("nats-js:siroq.msg.orders.>?servers=nats://alice:topsecret@broker:4222&token=my-secret-tok&stream=SIROQ_MSG")
		require.NoError(t, err)
		redacted := ep.URI()
		assert.NotContains(t, redacted, "topsecret")
		assert.NotContains(t, redacted, "my-secret-tok")
		assert.Contains(t, redacted, "broker:4222")
	})
}

func TestJetStream_PublishPubAckAndDeduplication(t *testing.T) {
	ns := runEmbeddedJetStreamServer(t)
	js := mustCreateStream(t, ns.ClientURL(), jetstream.StreamConfig{
		Name:       "ORDERS",
		Subjects:   []string{"orders.>"},
		Duplicates: 2 * time.Minute,
	})

	ctx := gocamel.NewCamelContext()
	natsComp := NewNATSComponent()
	ctx.AddComponent("nats", natsComp)
	ctx.AddComponent("nats-js", natsComp)

	ep, err := ctx.CreateEndpoint(fmt.Sprintf(
		"nats-js:orders.created?servers=%s&stream=ORDERS&msgIdHeader=X-Siroq-Idempotency-Key",
		ns.ClientURL(),
	))
	require.NoError(t, err)

	prod, err := ep.CreateProducer()
	require.NoError(t, err)
	require.NoError(t, prod.Start(context.Background()))
	t.Cleanup(func() { _ = prod.Stop() })

	// First publish
	ex1 := gocamel.NewExchange(context.Background())
	ex1.In.SetBody(`{"id":"ord-1"}`)
	ex1.In.SetHeader("X-Siroq-Idempotency-Key", "idem-001")
	require.NoError(t, prod.Send(ex1))

	streamName, ok := ex1.GetHeaderAsString(CamelNATSStream)
	assert.True(t, ok)
	assert.Equal(t, "ORDERS", streamName)
	seq1, ok := ex1.In.GetHeader(CamelNATSStreamSequence)
	require.True(t, ok)
	assert.Equal(t, uint64(1), seq1)
	dup1, ok := ex1.GetHeaderAsBool(CamelNATSDuplicate)
	assert.True(t, ok)
	assert.False(t, dup1)

	// Duplicate publish with same msgIdHeader -> deduplicated by JetStream
	ex2 := gocamel.NewExchange(context.Background())
	ex2.In.SetBody(`{"id":"ord-1"}`)
	ex2.In.SetHeader("X-Siroq-Idempotency-Key", "idem-001")
	require.NoError(t, prod.Send(ex2))

	dup2, ok := ex2.GetHeaderAsBool(CamelNATSDuplicate)
	assert.True(t, ok)
	assert.True(t, dup2)
	seq2, _ := ex2.In.GetHeader(CamelNATSStreamSequence)
	assert.Equal(t, uint64(1), seq2)

	// Stream should contain only 1 message.
	info, err := js.Stream(context.Background(), "ORDERS")
	require.NoError(t, err)
	stInfo, err := info.Info(context.Background())
	require.NoError(t, err)
	assert.Equal(t, uint64(1), stInfo.State.Msgs)

	// Publishing with wrong expected stream fails.
	wrongEp, err := ctx.CreateEndpoint(fmt.Sprintf(
		"nats-js:orders.created?servers=%s&stream=OTHER_STREAM",
		ns.ClientURL(),
	))
	require.NoError(t, err)
	wrongProd, err := wrongEp.CreateProducer()
	require.NoError(t, err)
	require.NoError(t, wrongProd.Start(context.Background()))
	t.Cleanup(func() { _ = wrongProd.Stop() })

	ex3 := gocamel.NewExchange(context.Background())
	ex3.In.SetBody("mismatch")
	assert.Error(t, wrongProd.Send(ex3))
}

func TestJetStream_HeaderPropagationAndSecurity(t *testing.T) {
	ns := runEmbeddedJetStreamServer(t)
	mustCreateStream(t, ns.ClientURL(), jetstream.StreamConfig{
		Name:     "SIROQ_MSG",
		Subjects: []string{"siroq.msg.>"},
	})

	ctx := gocamel.NewCamelContext()
	natsComp := NewNATSComponent().SetDefaultServers(ns.ClientURL())
	ctx.AddComponent("nats", natsComp)
	ctx.AddComponent("nats-js", natsComp)

	received := make(chan *gocamel.Exchange, 4)

	_, err := ctx.CreateRouteBuilder().
		From("nats-js:siroq.msg.orders.>?stream=SIROQ_MSG&durable=hdr-worker").
		ProcessFunc(func(e *gocamel.Exchange) error {
			received <- e.DeepCopy()
			return nil
		}).
		Build()
	require.NoError(t, err)

	_, err = ctx.CreateRouteBuilder().
		From("direct:pub").
		To("nats-js:siroq.msg.orders.created?stream=SIROQ_MSG&msgIdHeader=X-Siroq-Idempotency-Key").
		Build()
	require.NoError(t, err)

	require.NoError(t, ctx.Start())
	t.Cleanup(func() { _ = ctx.Stop() })

	pub, err := ctx.GetProducer("direct:pub")
	require.NoError(t, err)

	ex := gocamel.NewExchange(context.Background())
	ex.In.SetBody("order-payload")
	ex.In.SetHeader("X-Siroq-Correlation-Id", "corr-42")
	ex.In.SetHeader("X-Siroq-TTL", "60000")
	ex.In.SetHeader("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	ex.In.SetHeader("X-Siroq-Idempotency-Key", "msg-99")
	// Sensitive and internal headers must NOT leak onto NATS.
	ex.In.SetHeader("Authorization", "Bearer top-secret")
	ex.In.SetHeader("Cookie", "session=abc")
	ex.In.SetHeader("CamelFileName", "../../etc/passwd")
	ex.In.SetHeader("Nats-Rollup", "sub")

	require.NoError(t, pub.Send(ex))

	select {
	case got := <-received:
		assert.Equal(t, []byte("order-payload"), got.In.GetBody())
		// Exact header key casing preserved!
		corr, ok := got.GetHeaderAsString("X-Siroq-Correlation-Id")
		assert.True(t, ok)
		assert.Equal(t, "corr-42", corr)

		ttl, ok := got.GetHeaderAsString("X-Siroq-TTL")
		assert.True(t, ok)
		assert.Equal(t, "60000", ttl)

		tp, ok := got.GetHeaderAsString("traceparent")
		assert.True(t, ok)
		assert.Equal(t, "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", tp)

		// Camel metadata headers populated.
		subj, _ := got.GetHeaderAsString(CamelNATSSubject)
		assert.Equal(t, "siroq.msg.orders.created", subj)
		streamName, _ := got.GetHeaderAsString(CamelNATSStream)
		assert.Equal(t, "SIROQ_MSG", streamName)
		msgID, _ := got.GetHeaderAsString(CamelNATSMessageID)
		assert.Equal(t, "msg-99", msgID)
		numDeliv, _ := got.In.GetHeader(CamelNATSNumDelivered)
		assert.Equal(t, uint64(1), numDeliv)

		// Sensitive, internal, and reserved headers were NOT forwarded.
		assert.False(t, got.In.HasHeader("Authorization"))
		assert.False(t, got.In.HasHeader("Cookie"))
		assert.False(t, got.In.HasHeader("CamelFileName"))
		assert.False(t, got.In.HasHeader("Nats-Rollup"))
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for JetStream message")
	}

	// Outbound header containing CRLF is rejected to prevent header injection.
	badEx := gocamel.NewExchange(context.Background())
	badEx.In.SetBody("bad")
	badEx.In.SetHeader("X-Siroq-Meta-Note", "ok\r\nEvil: injected")
	err = pub.Send(badEx)
	assert.ErrorContains(t, err, "forbidden control characters")

	// External publisher sending a Camel* header directly to NATS must be stripped on inbound.
	rawNC, err := nats.Connect(ns.ClientURL())
	require.NoError(t, err)
	defer rawNC.Close()
	rawJS, err := jetstream.New(rawNC)
	require.NoError(t, err)

	rawMsg := &nats.Msg{
		Subject: "siroq.msg.orders.forged",
		Data:    []byte("forged"),
		Header: nats.Header{
			"CamelFileName": []string{"../../evil"},
			"X-Siroq-Type":  []string{"order.created.v1"},
		},
	}
	_, err = rawJS.PublishMsg(context.Background(), rawMsg)
	require.NoError(t, err)

	select {
	case got := <-received:
		assert.False(t, got.In.HasHeader("CamelFileName"))
		typ, ok := got.GetHeaderAsString("X-Siroq-Type")
		assert.True(t, ok)
		assert.Equal(t, "order.created.v1", typ)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for forged header test message")
	}
}

func TestJetStream_AutoAck_RetryNakDelayAndDLQ(t *testing.T) {
	ns := runEmbeddedJetStreamServer(t)
	js := mustCreateStream(t, ns.ClientURL(), jetstream.StreamConfig{
		Name:     "SIROQ_MSG",
		Subjects: []string{"siroq.msg.>"},
	})
	mustCreateStream(t, ns.ClientURL(), jetstream.StreamConfig{
		Name:     "SIROQ_DLQ",
		Subjects: []string{"siroq.dlq.>"},
	})

	ctx := gocamel.NewCamelContext()
	natsComp := NewNATSComponent().SetDefaultServers(ns.ClientURL())
	ctx.AddComponent("nats", natsComp)
	ctx.AddComponent("nats-js", natsComp)

	var transientAttempts atomic.Int32
	var poisonAttempts atomic.Int32
	var transientRetryGap atomic.Int64
	var firstTransientTime atomic.Int64

	succeeded := make(chan string, 4)
	dlqReceived := make(chan *gocamel.Exchange, 4)

	// Main worker route: maxDeliver=3, nakDelay=80ms, dlqSubject=siroq.dlq.orders
	_, err := ctx.CreateRouteBuilder().
		SetID("orders-worker").
		From("nats-js:siroq.msg.orders?stream=SIROQ_MSG&durable=orders-worker&maxDeliver=3&nakDelay=80ms&dlqSubject=siroq.dlq.orders&dlqStream=SIROQ_DLQ").
		ProcessFunc(func(e *gocamel.Exchange) error {
			body := string(e.In.GetBody().([]byte))
			switch body {
			case "transient":
				attempt := transientAttempts.Add(1)
				if attempt == 1 {
					firstTransientTime.Store(time.Now().UnixNano())
					return errors.New("temporary downstream outage")
				}
				transientRetryGap.Store(time.Now().UnixNano() - firstTransientTime.Load())
				succeeded <- body
				return nil
			case "poison":
				poisonAttempts.Add(1)
				// Mutating the exchange body must NOT corrupt the original payload sent to DLQ.
				e.In.SetBody("mutated-body")
				return errors.New("permanent schema failure\nwith newline")
			default:
				succeeded <- body
				return nil
			}
		}).
		Build()
	require.NoError(t, err)

	// DLQ consumer route to verify dead-letter messages.
	_, err = ctx.CreateRouteBuilder().
		SetID("dlq-watcher").
		From("nats-js:siroq.dlq.orders?stream=SIROQ_DLQ&durable=dlq-watcher").
		ProcessFunc(func(e *gocamel.Exchange) error {
			dlqReceived <- e.DeepCopy()
			return nil
		}).
		Build()
	require.NoError(t, err)

	require.NoError(t, ctx.Start())
	t.Cleanup(func() { _ = ctx.Stop() })

	// Publish transient and poison messages.
	pub, err := ctx.GetProducer("nats-js:siroq.msg.orders?stream=SIROQ_MSG")
	require.NoError(t, err)

	exTransient := gocamel.NewExchange(context.Background())
	exTransient.In.SetBody("transient")
	require.NoError(t, pub.Send(exTransient))

	exPoison := gocamel.NewExchange(context.Background())
	exPoison.In.SetBody("poison")
	exPoison.In.SetHeader("X-Siroq-Correlation-Id", "corr-poison-1")
	exPoison.In.SetHeader("traceparent", "00-11111111111111111111111111111111-2222222222222222-01")
	require.NoError(t, pub.Send(exPoison))

	// Transient message succeeds on attempt 2 after >= nakDelay.
	select {
	case body := <-succeeded:
		assert.Equal(t, "transient", body)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for transient retry success")
	}
	assert.Equal(t, int32(2), transientAttempts.Load())
	assert.GreaterOrEqual(t, time.Duration(transientRetryGap.Load()), 60*time.Millisecond)

	// Poison message fails 3 times then lands in SIROQ_DLQ with original payload and metadata.
	select {
	case dlqEx := <-dlqReceived:
		assert.Equal(t, int32(3), poisonAttempts.Load())
		assert.Equal(t, []byte("poison"), dlqEx.In.GetBody(), "DLQ must preserve original payload bytes")

		corr, _ := dlqEx.GetHeaderAsString("X-Siroq-Correlation-Id")
		assert.Equal(t, "corr-poison-1", corr)
		tp, _ := dlqEx.GetHeaderAsString("traceparent")
		assert.Equal(t, "00-11111111111111111111111111111111-2222222222222222-01", tp)

		origSubj, _ := dlqEx.GetHeaderAsString(HeaderDLQOriginalSubject)
		assert.Equal(t, "siroq.msg.orders", origSubj)
		origStream, _ := dlqEx.GetHeaderAsString(HeaderDLQOriginalStream)
		assert.Equal(t, "SIROQ_MSG", origStream)
		delivCount, _ := dlqEx.GetHeaderAsString(HeaderDLQDeliveryCount)
		assert.Equal(t, "3", delivCount)
		errHdr, _ := dlqEx.GetHeaderAsString(HeaderDLQError)
		assert.Contains(t, errHdr, "permanent schema failure with newline")
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for DLQ message")
	}

	// Verify zero pending acks remain on SIROQ_MSG durable consumer.
	assert.Eventually(t, func() bool {
		cons, err := js.Consumer(context.Background(), "SIROQ_MSG", "orders-worker")
		if err != nil {
			return false
		}
		info, err := cons.Info(context.Background())
		return err == nil && info.NumAckPending == 0
	}, 3*time.Second, 20*time.Millisecond)
}

func TestJetStream_InteropWithGoCamelDeadLetterChannel(t *testing.T) {
	ns := runEmbeddedJetStreamServer(t)
	js := mustCreateStream(t, ns.ClientURL(), jetstream.StreamConfig{
		Name:     "ORDERS",
		Subjects: []string{"orders.>"},
	})

	ctx := gocamel.NewCamelContext()
	natsComp := NewNATSComponent().SetDefaultServers(ns.ClientURL())
	ctx.AddComponent("nats-js", natsComp)

	var processCalls atomic.Int32
	_, err := ctx.CreateRouteBuilder().
		From("nats-js:orders.in?stream=ORDERS&durable=dlc-worker&maxDeliver=5").
		DeadLetterChannel("mock:route-dlq", gocamel.MaxRedeliveries(0)).
		ProcessFunc(func(e *gocamel.Exchange) error {
			processCalls.Add(1)
			return errors.New("boom")
		}).
		Build()
	require.NoError(t, err)

	require.NoError(t, ctx.Start())
	t.Cleanup(func() { _ = ctx.Stop() })

	pub, err := ctx.GetProducer("nats-js:orders.in?stream=ORDERS")
	require.NoError(t, err)
	ex := gocamel.NewExchange(context.Background())
	ex.In.SetBody("fail-once")
	require.NoError(t, pub.Send(ex))

	mockDLQ, err := ctx.GetMockEndpoint("route-dlq")
	require.NoError(t, err)
	assert.Eventually(t, func() bool {
		return mockDLQ.MessageCount() == 1
	}, 3*time.Second, 20*time.Millisecond)

	// Consumer must Ack (not Nak) after DeadLetterChannel handled it -> 0 pending acks & single delivery.
	assert.Eventually(t, func() bool {
		cons, err := js.Consumer(context.Background(), "ORDERS", "dlc-worker")
		if err != nil {
			return false
		}
		info, err := cons.Info(context.Background())
		return err == nil && info.NumAckPending == 0
	}, 3*time.Second, 20*time.Millisecond)
	assert.Equal(t, int32(1), processCalls.Load())
}

func TestJetStream_ManualAckPolicy(t *testing.T) {
	ns := runEmbeddedJetStreamServer(t)
	js := mustCreateStream(t, ns.ClientURL(), jetstream.StreamConfig{
		Name:     "MANUAL",
		Subjects: []string{"manual.>"},
	})

	ctx := gocamel.NewCamelContext()
	natsComp := NewNATSComponent().SetDefaultServers(ns.ClientURL())
	ctx.AddComponent("nats-js", natsComp)

	var attempts atomic.Int32
	done := make(chan uint64, 1)

	_, err := ctx.CreateRouteBuilder().
		From("nats-js:manual.jobs?stream=MANUAL&durable=manual-worker&ackPolicy=manual&ackWait=150ms").
		ProcessFunc(func(e *gocamel.Exchange) error {
			ack, ok := GetJetStreamAck(e)
			require.True(t, ok, "JetStreamAck handle must be attached to exchange")

			n := attempts.Add(1)
			switch n {
			case 1:
				// Leave unsettled -> NATS redelivers once ackWait (150ms) expires.
				return nil
			case 2:
				require.NoError(t, ack.InProgress())
				assert.False(t, ack.Settled())
				require.NoError(t, ack.NakWithDelay(30*time.Millisecond))
				assert.True(t, ack.Settled())
				return nil
			default:
				require.NoError(t, ack.DoubleAck(context.Background()))
				assert.True(t, ack.Settled())
				// Second Ack is idempotent no-op.
				assert.NoError(t, ack.Ack())
				deliv, _ := e.In.GetHeader(CamelNATSNumDelivered)
				done <- deliv.(uint64)
				return nil
			}
		}).
		Build()
	require.NoError(t, err)

	require.NoError(t, ctx.Start())
	t.Cleanup(func() { _ = ctx.Stop() })

	pub, err := ctx.GetProducer("nats-js:manual.jobs?stream=MANUAL")
	require.NoError(t, err)
	ex := gocamel.NewExchange(context.Background())
	ex.In.SetBody("job-1")
	require.NoError(t, pub.Send(ex))

	select {
	case deliv := <-done:
		assert.Equal(t, uint64(3), deliv)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for manual ack completion")
	}

	assert.Eventually(t, func() bool {
		cons, err := js.Consumer(context.Background(), "MANUAL", "manual-worker")
		if err != nil {
			return false
		}
		info, err := cons.Info(context.Background())
		return err == nil && info.NumAckPending == 0
	}, 3*time.Second, 20*time.Millisecond)
}

func TestJetStream_CompetingConsumersViaQueueGroup(t *testing.T) {
	ns := runEmbeddedJetStreamServer(t)
	mustCreateStream(t, ns.ClientURL(), jetstream.StreamConfig{
		Name:     "WORK",
		Subjects: []string{"work.>"},
	})

	ctx := gocamel.NewCamelContext()
	natsComp := NewNATSComponent().SetDefaultServers(ns.ClientURL())
	ctx.AddComponent("nats-js", natsComp)

	const totalMsgs = 20
	var mu sync.Mutex
	seen := make(map[string]int)
	var worker1Count, worker2Count atomic.Int32

	makeWorker := func(counter *atomic.Int32) gocamel.ProcessorFunc {
		return func(e *gocamel.Exchange) error {
			body := string(e.In.GetBody().([]byte))
			counter.Add(1)
			// Brief work delay so both competing consumers pull messages.
			time.Sleep(5 * time.Millisecond)
			mu.Lock()
			seen[body]++
			mu.Unlock()
			return nil
		}
	}

	// Two separate endpoints using queueGroup=pool (mapped to shared durable pull consumer "pool").
	_, err := ctx.CreateRouteBuilder().
		SetID("worker-1").
		From("nats-js:work.tasks?stream=WORK&queueGroup=pool&prefetch=1").
		Process(makeWorker(&worker1Count)).
		Build()
	require.NoError(t, err)

	_, err = ctx.CreateRouteBuilder().
		SetID("worker-2").
		From("nats-js:work.tasks?stream=WORK&queueGroup=pool&prefetch=1").
		Process(makeWorker(&worker2Count)).
		Build()
	require.NoError(t, err)

	require.NoError(t, ctx.Start())
	t.Cleanup(func() { _ = ctx.Stop() })

	pub, err := ctx.GetProducer("nats-js:work.tasks?stream=WORK")
	require.NoError(t, err)
	for i := range totalMsgs {
		ex := gocamel.NewExchange(context.Background())
		ex.In.SetBody(fmt.Sprintf("task-%d", i))
		require.NoError(t, pub.Send(ex))
	}

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(seen) == totalMsgs
	}, 5*time.Second, 20*time.Millisecond)

	mu.Lock()
	for i := range totalMsgs {
		assert.Equal(t, 1, seen[fmt.Sprintf("task-%d", i)], "each message must be processed exactly once")
	}
	mu.Unlock()

	assert.Greater(t, worker1Count.Load(), int32(0), "worker-1 should have processed messages")
	assert.Greater(t, worker2Count.Load(), int32(0), "worker-2 should have processed messages")
}

func TestJetStream_GracefulStopFlushesInFlightAck(t *testing.T) {
	ns := runEmbeddedJetStreamServer(t)
	js := mustCreateStream(t, ns.ClientURL(), jetstream.StreamConfig{
		Name:     "GRACE",
		Subjects: []string{"grace.>"},
	})

	ctx := gocamel.NewCamelContext()
	natsComp := NewNATSComponent().SetDefaultServers(ns.ClientURL())
	ctx.AddComponent("nats-js", natsComp)

	entered := make(chan struct{})
	release := make(chan struct{})

	_, err := ctx.CreateRouteBuilder().
		SetID("slow-worker").
		From("nats-js:grace.jobs?stream=GRACE&durable=grace-worker&doubleAck=true").
		ProcessFunc(func(e *gocamel.Exchange) error {
			close(entered)
			<-release
			return nil
		}).
		Build()
	require.NoError(t, err)

	require.NoError(t, ctx.Start())

	pub, err := ctx.GetProducer("nats-js:grace.jobs?stream=GRACE")
	require.NoError(t, err)
	ex := gocamel.NewExchange(context.Background())
	ex.In.SetBody("in-flight-job")
	require.NoError(t, pub.Send(ex))

	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("consumer did not receive in-flight message")
	}

	stopDone := make(chan error, 1)
	go func() {
		stopDone <- ctx.GracefulStop(5 * time.Second)
	}()

	// Stop must wait for the in-flight processor to finish.
	select {
	case err := <-stopDone:
		t.Fatalf("GracefulStop returned before in-flight processor finished: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	// Release processor; UnitOfWork DoubleAck runs with WithoutCancel and flushes before closing conn.
	close(release)

	select {
	case err := <-stopDone:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("GracefulStop timed out after releasing processor")
	}

	cons, err := js.Consumer(context.Background(), "GRACE", "grace-worker")
	require.NoError(t, err)
	info, err := cons.Info(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 0, info.NumAckPending, "in-flight message must be acknowledged on the server before shutdown completes")
	assert.Equal(t, uint64(1), info.AckFloor.Stream)
}

func TestJetStream_TokenAuthAndDefaultExternalConn(t *testing.T) {
	t.Run("token authentication via URI with redaction", func(t *testing.T) {
		ns := runEmbeddedJetStreamServer(t, func(opts *server.Options) {
			opts.Authorization = "siroq-super-secret"
		})
		mustCreateStream(t, ns.ClientURL(), jetstream.StreamConfig{
			Name:     "SEC",
			Subjects: []string{"sec.>"},
		}, nats.Token("siroq-super-secret"))

		ctx := gocamel.NewCamelContext()
		natsComp := NewNATSComponent()
		ctx.AddComponent("nats-js", natsComp)

		got := make(chan string, 1)
		uri := fmt.Sprintf("nats-js:sec.events?servers=%s&token=siroq-super-secret&stream=SEC&durable=sec-worker", ns.ClientURL())

		ep, err := ctx.CreateEndpoint(uri)
		require.NoError(t, err)
		assert.NotContains(t, ep.URI(), "siroq-super-secret")

		_, err = ctx.CreateRouteBuilder().
			From(uri).
			ProcessFunc(func(e *gocamel.Exchange) error {
				got <- string(e.In.GetBody().([]byte))
				return nil
			}).
			Build()
		require.NoError(t, err)

		require.NoError(t, ctx.Start())
		t.Cleanup(func() { _ = ctx.Stop() })

		pub, err := ctx.GetProducer(fmt.Sprintf("nats-js:sec.events?servers=%s&token=siroq-super-secret&stream=SEC", ns.ClientURL()))
		require.NoError(t, err)
		ex := gocamel.NewExchange(context.Background())
		ex.In.SetBody("classified")
		require.NoError(t, pub.Send(ex))

		select {
		case body := <-got:
			assert.Equal(t, "classified", body)
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for authenticated JetStream message")
		}
	})

	t.Run("SetDefaultConn shares externally managed connection without closing it", func(t *testing.T) {
		ns := runEmbeddedJetStreamServer(t)
		mustCreateStream(t, ns.ClientURL(), jetstream.StreamConfig{
			Name:     "EXT",
			Subjects: []string{"ext.>"},
		})

		extConn, err := nats.Connect(ns.ClientURL())
		require.NoError(t, err)
		t.Cleanup(extConn.Close)

		ctx := gocamel.NewCamelContext()
		natsComp := NewNATSComponent().SetDefaultConn(extConn)
		ctx.AddComponent("nats-js", natsComp)

		got := make(chan string, 1)
		_, err = ctx.CreateRouteBuilder().
			From("nats-js:ext.items?stream=EXT&durable=ext-worker").
			ProcessFunc(func(e *gocamel.Exchange) error {
				got <- string(e.In.GetBody().([]byte))
				return nil
			}).
			Build()
		require.NoError(t, err)

		require.NoError(t, ctx.Start())

		pub, err := ctx.GetProducer("nats-js:ext.items?stream=EXT")
		require.NoError(t, err)
		ex := gocamel.NewExchange(context.Background())
		ex.In.SetBody("shared-conn-ok")
		require.NoError(t, pub.Send(ex))

		select {
		case body := <-got:
			assert.Equal(t, "shared-conn-ok", body)
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for message via external conn")
		}

		require.NoError(t, ctx.Stop())
		assert.False(t, extConn.IsClosed(), "externally supplied NATS connection must not be closed by route Stop")
	})
}

func TestJetStream_RecoversAfterBrokerRestart(t *testing.T) {
	storeDir := t.TempDir()
	ns1, err := server.NewServer(&server.Options{
		Host:      "127.0.0.1",
		Port:      -1,
		JetStream: true,
		StoreDir:  storeDir,
	})
	require.NoError(t, err)
	go ns1.Start()
	require.True(t, ns1.ReadyForConnections(5*time.Second))

	tcpAddr, ok := ns1.Addr().(*net.TCPAddr)
	require.True(t, ok)
	port := tcpAddr.Port
	clientURL := ns1.ClientURL()

	mustCreateStream(t, clientURL, jetstream.StreamConfig{
		Name:     "RESILIENT",
		Subjects: []string{"resilient.>"},
	})

	ctx := gocamel.NewCamelContext()
	natsComp := NewNATSComponent().SetDefaultServers(clientURL)
	ctx.AddComponent("nats-js", natsComp)

	received := make(chan string, 4)
	_, err = ctx.CreateRouteBuilder().
		From("nats-js:resilient.events?stream=RESILIENT&durable=resilient-worker").
		ProcessFunc(func(e *gocamel.Exchange) error {
			received <- string(e.In.GetBody().([]byte))
			return nil
		}).
		Build()
	require.NoError(t, err)

	require.NoError(t, ctx.Start())
	t.Cleanup(func() { _ = ctx.Stop() })

	// Send before restart
	pub, err := ctx.GetProducer("nats-js:resilient.events?stream=RESILIENT")
	require.NoError(t, err)
	ex1 := gocamel.NewExchange(context.Background())
	ex1.In.SetBody("before-restart")
	require.NoError(t, pub.Send(ex1))

	select {
	case body := <-received:
		assert.Equal(t, "before-restart", body)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for pre-restart message")
	}

	// Restart embedded JetStream broker on the same port and StoreDir.
	ns1.Shutdown()
	ns1.WaitForShutdown()

	ns2, err := server.NewServer(&server.Options{
		Host:      "127.0.0.1",
		Port:      port,
		JetStream: true,
		StoreDir:  storeDir,
	})
	require.NoError(t, err)
	go ns2.Start()
	t.Cleanup(func() {
		ns2.Shutdown()
		ns2.WaitForShutdown()
	})
	require.True(t, ns2.ReadyForConnections(5*time.Second))

	// Publish after restart via a fresh client and verify consumer recovers.
	assert.Eventually(t, func() bool {
		nc, err := nats.Connect(ns2.ClientURL())
		if err != nil {
			return false
		}
		defer nc.Close()
		js, err := jetstream.New(nc)
		if err != nil {
			return false
		}
		_, err = js.Publish(context.Background(), "resilient.events", []byte("after-restart"))
		return err == nil
	}, 5*time.Second, 50*time.Millisecond)

	select {
	case body := <-received:
		assert.Equal(t, "after-restart", body)
	case <-time.After(5 * time.Second):
		t.Fatal("consumer did not recover after JetStream broker restart")
	}
}

func TestCoreNATS_QueueGroupAndHeaders(t *testing.T) {
	ns := runEmbeddedNatsServer(t)
	t.Cleanup(ns.Shutdown)

	ctx := gocamel.NewCamelContext()
	natsComp := NewNATSComponent().SetDefaultServers(ns.ClientURL())
	ctx.AddComponent("nats", natsComp)

	received := make(chan *gocamel.Exchange, 4)
	_, err := ctx.CreateRouteBuilder().
		From("nats:core.events?queueGroup=core-workers").
		ProcessFunc(func(e *gocamel.Exchange) error {
			received <- e.DeepCopy()
			return nil
		}).
		Build()
	require.NoError(t, err)

	require.NoError(t, ctx.Start())
	t.Cleanup(func() { _ = ctx.Stop() })

	pub, err := ctx.GetProducer("nats:core.events")
	require.NoError(t, err)

	assert.Eventually(t, func() bool {
		ex := gocamel.NewExchange(context.Background())
		ex.In.SetBody("hello-core")
		ex.In.SetHeader("X-Siroq-Source", "erp")
		ex.In.SetHeader("traceparent", "00-abcd-1234-01")
		if err := pub.Send(ex); err != nil {
			return false
		}
		select {
		case got := <-received:
			src, _ := got.GetHeaderAsString("X-Siroq-Source")
			tp, _ := got.GetHeaderAsString("traceparent")
			return string(got.In.GetBody().([]byte)) == "hello-core" && src == "erp" && tp == "00-abcd-1234-01"
		case <-time.After(100 * time.Millisecond):
			return false
		}
	}, 3*time.Second, 20*time.Millisecond)
}
