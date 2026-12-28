// Command nats-jetstream-yaml demonstrates loading a GoCamel YAML DSL route
// with PropertyResolver/SecretResolver placeholders, dry-run graph export,
// NATS JetStream retry + DLQ, global interceptors, and route lifecycle hooks.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/tranchida/gocamel"
	natscomp "github.com/tranchida/gocamel/components/nats"
	yamldsl "github.com/tranchida/gocamel/dsl/yaml"
)

//go:embed routes.yaml
var routesYAML []byte

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	storeDir, err := os.MkdirTemp("", "gocamel-js-example-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(storeDir)

	const authToken = "demo-nats-secret-token"
	ns, err := server.NewServer(&server.Options{
		Host:          "127.0.0.1",
		Port:          -1,
		JetStream:     true,
		StoreDir:      storeDir,
		Authorization: authToken,
	})
	if err != nil {
		return err
	}
	go ns.Start()
	defer func() {
		ns.Shutdown()
		ns.WaitForShutdown()
	}()
	if !ns.ReadyForConnections(5 * time.Second) {
		return errors.New("embedded NATS server did not become ready")
	}

	nc, err := nats.Connect(ns.ClientURL(), nats.Token(authToken))
	if err != nil {
		return err
	}
	defer nc.Close()

	js, err := jetstream.New(nc)
	if err != nil {
		return err
	}
	for _, cfg := range []jetstream.StreamConfig{
		{Name: "SIROQ_MSG", Subjects: []string{"siroq.msg.>"}, Duplicates: 2 * time.Minute},
		{Name: "SIROQ_DLQ", Subjects: []string{"siroq.dlq.>"}},
	} {
		if _, err := js.CreateOrUpdateStream(context.Background(), cfg); err != nil {
			return err
		}
	}

	graph, err := yamldsl.ParseAndValidate(routesYAML)
	if err != nil {
		return err
	}
	graphJSON, err := json.MarshalIndent(graph.Routes[0].FlowGraph(), "", "  ")
	if err != nil {
		return err
	}
	fmt.Printf("Validated route graph (props=%v, secrets=%v):\n%s\n", graph.Properties, graph.Secrets, string(graphJSON))

	camelCtx := gocamel.NewCamelContext()
	ncComp := natscomp.NewNATSComponent()
	camelCtx.AddComponent("nats", ncComp)
	camelCtx.AddComponent("nats-js", ncComp)

	var handled atomic.Int64
	camelCtx.AddGlobalInterceptor(func(route *gocamel.Route, next func(*gocamel.Exchange) error) func(*gocamel.Exchange) error {
		return func(ex *gocamel.Exchange) error {
			handled.Add(1)
			return next(ex)
		}
	})
	unsub := camelCtx.OnRouteStateChange(func(ev gocamel.RouteStateEvent) {
		fmt.Printf("Route %s: %s -> %s\n", ev.RouteID, ev.OldState, ev.NewState)
	})
	defer unsub()

	camelCtx.GetComponentRegistry().Bind("processOrder", gocamel.ProcessorFunc(func(ex *gocamel.Exchange) error {
		fmt.Printf("Processing order: %s\n", string(ex.In.GetBody().([]byte)))
		return nil
	}))

	_, err = yamldsl.LoadRoutesFromBytes(camelCtx, routesYAML,
		yamldsl.WithPropertyResolver(yamldsl.MapPropertyResolver{
			"nats.url": ns.ClientURL(),
		}),
		yamldsl.WithSecretResolver(yamldsl.MapSecretResolver{
			"nats.token":    authToken,
			"erp.api_token": "erp-secret-xyz",
		}),
	)
	if err != nil {
		return err
	}

	if err := camelCtx.Start(); err != nil {
		return err
	}

	msg := &nats.Msg{
		Subject: "siroq.msg.orders.ingest",
		Data:    []byte(`{"orderId":"ORD-1001"}`),
		Header: nats.Header{
			"X-Siroq-Correlation-Id":  []string{"corr-demo-1"},
			"X-Siroq-Idempotency-Key": []string{"idem-demo-1"},
			"traceparent":             []string{"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"},
		},
	}
	if _, err := js.PublishMsg(context.Background(), msg); err != nil {
		return err
	}

	time.Sleep(150 * time.Millisecond)
	fmt.Printf("Total intercepted deliveries: %d\n", handled.Load())
	return camelCtx.GracefulStop(5 * time.Second)
}
