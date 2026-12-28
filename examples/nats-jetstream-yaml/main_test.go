package main

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tranchida/gocamel"
	natscomp "github.com/tranchida/gocamel/components/nats"
	yamldsl "github.com/tranchida/gocamel/dsl/yaml"
)

// TestPhase0_YAMLJetStreamRetryDLQAndSecretResolution verifies the Phase 0
// completion criterion end-to-end:
//   - Dry-run validation and Graph/FlowGraph export without exposing secrets
//   - YAML route loaded with PropertyResolver and SecretResolver
//   - Authenticated NATS JetStream stream consumption with retries (maxDeliver + nakDelay)
//   - Automatic DLQ routing on maxDeliver exhaustion preserving original payload & headers
//   - Deduplication via msgIdHeader (Nats-Msg-Id) and X-Siroq-* / traceparent propagation
//   - Global interceptor (AddGlobalInterceptor), lifecycle hooks (OnRouteStateChange), and GracefulStop
func TestPhase0_YAMLJetStreamRetryDLQAndSecretResolution(t *testing.T) {
	const (
		natsSecret = "siroq-nats-secret-phase0-token"
		erpSecret  = "siroq-erp-secret-${body}-token"
	)

	ns, err := server.NewServer(&server.Options{
		Host:          "127.0.0.1",
		Port:          -1,
		JetStream:     true,
		StoreDir:      t.TempDir(),
		Authorization: natsSecret,
	})
	require.NoError(t, err)
	go ns.Start()
	require.True(t, ns.ReadyForConnections(5*time.Second), "embedded JetStream server did not start")
	t.Cleanup(func() {
		ns.Shutdown()
		ns.WaitForShutdown()
	})

	adminConn, err := nats.Connect(ns.ClientURL(), nats.Token(natsSecret))
	require.NoError(t, err)
	t.Cleanup(adminConn.Close)

	js, err := jetstream.New(adminConn)
	require.NoError(t, err)

	_, err = js.CreateOrUpdateStream(context.Background(), jetstream.StreamConfig{
		Name:       "SIROQ_MSG",
		Subjects:   []string{"siroq.msg.>"},
		Duplicates: 2 * time.Minute,
	})
	require.NoError(t, err)
	_, err = js.CreateOrUpdateStream(context.Background(), jetstream.StreamConfig{
		Name:     "SIROQ_DLQ",
		Subjects: []string{"siroq.dlq.>"},
	})
	require.NoError(t, err)

	// 1. Dry-run validation + Graph export (must never expose resolved secrets).
	propResolver := yamldsl.MapPropertyResolver{
		"nats.url":          ns.ClientURL(),
		"orders.maxDeliver": "3",
		"orders.nakDelay":   "50ms",
	}
	secretResolver := yamldsl.MapSecretResolver{
		"nats.token":    natsSecret,
		"erp.api_token": erpSecret,
	}

	graph, err := yamldsl.ParseAndValidate(routesYAML,
		yamldsl.WithPropertyResolver(propResolver),
		yamldsl.WithSecretResolver(secretResolver),
		yamldsl.WithAllowedSchemes("nats-js"),
		yamldsl.WithRequirePlaceholders(true),
	)
	require.NoError(t, err)
	require.Len(t, graph.Routes, 1)
	assert.Equal(t, []string{"nats.url", "orders.maxDeliver", "orders.nakDelay"}, graph.Properties)
	assert.Equal(t, []string{"erp.api_token", "nats.token"}, graph.Secrets)
	assert.Equal(t, []string{"nats-js"}, graph.EndpointSchemes)
	assert.Equal(t, []yamldsl.BeanRef{{Name: "processOrder", Kind: "process"}}, graph.ReferencedBeans)

	graphJSON, err := json.Marshal(graph)
	require.NoError(t, err)
	assert.NotContains(t, string(graphJSON), natsSecret)
	assert.NotContains(t, string(graphJSON), erpSecret)

	fg := graph.Routes[0].FlowGraph()
	assert.Equal(t, "orders-ingest", fg.RouteID)
	assert.GreaterOrEqual(t, len(fg.Nodes), 5)
	assert.GreaterOrEqual(t, len(fg.Edges), 4)

	// 2. Wire CamelContext with components, global interceptor, lifecycle hook, and processor bean.
	camelCtx := gocamel.NewCamelContext()
	nc := natscomp.NewNATSComponent()
	camelCtx.AddComponent("nats", nc)
	camelCtx.AddComponent("nats-js", nc)

	var interceptedCount atomic.Int32
	camelCtx.AddGlobalInterceptor(func(route *gocamel.Route, next func(*gocamel.Exchange) error) func(*gocamel.Exchange) error {
		routeID := route.ID
		return func(ex *gocamel.Exchange) error {
			if routeID == "orders-ingest" {
				interceptedCount.Add(1)
			}
			return next(ex)
		}
	})

	var stateMu sync.Mutex
	var stateTransitions []gocamel.RouteState
	unsub := camelCtx.OnRouteStateChange(func(ev gocamel.RouteStateEvent) {
		if ev.RouteID == "orders-ingest" {
			stateMu.Lock()
			stateTransitions = append(stateTransitions, ev.NewState)
			stateMu.Unlock()
		}
	})
	defer unsub()

	var transientAttempts atomic.Int32
	var poisonAttempts atomic.Int32
	var sawResolvedERPSecret atomic.Bool

	camelCtx.GetComponentRegistry().Bind("processOrder", gocamel.ProcessorFunc(func(ex *gocamel.Exchange) error {
		tok, ok := ex.GetHeaderAsString("X-ERP-Token")
		if ok && tok == "Bearer "+erpSecret {
			sawResolvedERPSecret.Store(true)
		}

		body := string(ex.In.GetBody().([]byte))
		switch body {
		case "transient-order":
			if transientAttempts.Add(1) == 1 {
				return errors.New("temporary ERP timeout")
			}
			return nil
		case "poison-order":
			poisonAttempts.Add(1)
			return errors.New("invalid order schema")
		default:
			return nil
		}
	}))

	routes, err := yamldsl.LoadRoutesFromBytes(camelCtx, routesYAML,
		yamldsl.WithPropertyResolver(propResolver),
		yamldsl.WithSecretResolver(secretResolver),
	)
	require.NoError(t, err)
	require.Len(t, routes, 1)

	// Consumer observers for processed orders and DLQ.
	processedCh := make(chan *gocamel.Exchange, 8)
	dlqCh := make(chan *gocamel.Exchange, 8)

	_, err = camelCtx.CreateRouteBuilder().
		SetID("processed-observer").
		From("nats-js:siroq.msg.orders.processed?servers=" + ns.ClientURL() + "&token=" + natsSecret + "&stream=SIROQ_MSG&durable=processed-obs").
		ProcessFunc(func(ex *gocamel.Exchange) error {
			processedCh <- ex.DeepCopy()
			return nil
		}).
		Build()
	require.NoError(t, err)

	_, err = camelCtx.CreateRouteBuilder().
		SetID("dlq-observer").
		From("nats-js:siroq.dlq.orders.ingest?servers=" + ns.ClientURL() + "&token=" + natsSecret + "&stream=SIROQ_DLQ&durable=dlq-obs").
		ProcessFunc(func(ex *gocamel.Exchange) error {
			dlqCh <- ex.DeepCopy()
			return nil
		}).
		Build()
	require.NoError(t, err)

	require.NoError(t, camelCtx.Start())

	// 3. Publish nominal, transient, and poison orders into SIROQ_MSG.
	publishOrder := func(payload, corrID, idemKey, traceParent string) {
		msg := &nats.Msg{
			Subject: "siroq.msg.orders.ingest",
			Data:    []byte(payload),
			Header: nats.Header{
				"X-Siroq-Correlation-Id":  []string{corrID},
				"X-Siroq-Idempotency-Key": []string{idemKey},
				"traceparent":             []string{traceParent},
			},
		}
		_, pubErr := js.PublishMsg(context.Background(), msg, jetstream.WithMsgID(idemKey))
		require.NoError(t, pubErr)
	}

	publishOrder("nominal-order", "corr-1", "idem-1", "00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-1111111111111111-01")
	// Duplicate publish with identical idemKey -> deduplicated at stream ingest.
	publishOrder("nominal-order", "corr-1", "idem-1", "00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-1111111111111111-01")
	publishOrder("transient-order", "corr-2", "idem-2", "00-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-2222222222222222-01")
	publishOrder("poison-order", "corr-3", "idem-3", "00-cccccccccccccccccccccccccccccccc-3333333333333333-01")

	// Collect 2 processed orders (nominal + transient after retry).
	processed := make(map[string]*gocamel.Exchange)
	for len(processed) < 2 {
		select {
		case ex := <-processedCh:
			body := string(ex.In.GetBody().([]byte))
			processed[body] = ex
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for processed orders; got %d", len(processed))
		}
	}

	assert.True(t, sawResolvedERPSecret.Load(), "processor must have seen resolved erp.api_token secret")
	assert.Equal(t, int32(2), transientAttempts.Load(), "transient order must succeed on attempt 2")

	nom := processed["nominal-order"]
	require.NotNil(t, nom)
	corr, _ := nom.GetHeaderAsString("X-Siroq-Correlation-Id")
	assert.Equal(t, "corr-1", corr)
	tp, _ := nom.GetHeaderAsString("traceparent")
	assert.Equal(t, "00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-1111111111111111-01", tp)
	msgID, _ := nom.GetHeaderAsString(natscomp.CamelNATSMessageID)
	assert.Equal(t, "processed-idem-1", msgID)
	assert.False(t, nom.In.HasHeader("X-ERP-Token"), "removed secret header must not leak downstream")

	// Collect poison order from SIROQ_DLQ after 3 attempts.
	select {
	case dlqEx := <-dlqCh:
		assert.Equal(t, int32(3), poisonAttempts.Load())
		assert.Equal(t, []byte("poison-order"), dlqEx.In.GetBody())

		dlqCorr, _ := dlqEx.GetHeaderAsString("X-Siroq-Correlation-Id")
		assert.Equal(t, "corr-3", dlqCorr)
		dlqTP, _ := dlqEx.GetHeaderAsString("traceparent")
		assert.Equal(t, "00-cccccccccccccccccccccccccccccccc-3333333333333333-01", dlqTP)
		origSubj, _ := dlqEx.GetHeaderAsString(natscomp.HeaderDLQOriginalSubject)
		assert.Equal(t, "siroq.msg.orders.ingest", origSubj)
		delivCount, _ := dlqEx.GetHeaderAsString(natscomp.HeaderDLQDeliveryCount)
		assert.Equal(t, "3", delivCount)
		dlqErr, _ := dlqEx.GetHeaderAsString(natscomp.HeaderDLQError)
		assert.Contains(t, dlqErr, "invalid order schema")
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for poison order on SIROQ_DLQ")
	}

	// Verify 0 pending acks remain on SIROQ_MSG consumer and global interceptor observed all 6 deliveries (1 + 2 + 3).
	assert.Eventually(t, func() bool {
		cons, err := js.Consumer(context.Background(), "SIROQ_MSG", "orders-worker")
		if err != nil {
			return false
		}
		info, err := cons.Info(context.Background())
		return err == nil && info.NumAckPending == 0
	}, 3*time.Second, 20*time.Millisecond)
	assert.Equal(t, int32(6), interceptedCount.Load())

	// 4. GracefulStop and lifecycle transitions check.
	require.NoError(t, camelCtx.GracefulStop(5*time.Second))

	stateMu.Lock()
	assert.Equal(t, []gocamel.RouteState{
		gocamel.RouteStateStarting,
		gocamel.RouteStateStarted,
		gocamel.RouteStateStopping,
		gocamel.RouteStateStopped,
	}, stateTransitions)
	stateMu.Unlock()
}
