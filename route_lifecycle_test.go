package gocamel

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCamelContext_AddGlobalInterceptor(t *testing.T) {
	t.Run("runs global interceptors outermost before route interceptors", func(t *testing.T) {
		ctx := NewCamelContext()
		var order []string

		ctx.AddGlobalInterceptor(nil) // ignored
		ctx.AddGlobalInterceptor(func(route *Route, next func(*Exchange) error) func(*Exchange) error {
			capturedID := route.ID
			return func(ex *Exchange) error {
				order = append(order, "global-1:before:"+capturedID)
				err := next(ex)
				order = append(order, "global-1:after:"+capturedID)
				return err
			}
		})
		ctx.AddGlobalInterceptor(func(route *Route, next func(*Exchange) error) func(*Exchange) error {
			return func(ex *Exchange) error {
				order = append(order, "global-2:before")
				err := next(ex)
				order = append(order, "global-2:after")
				return err
			}
		})

		_, err := ctx.CreateRouteBuilder().
			SetID("orders").
			From("direct:orders").
			Intercept(func(route *Route, next func(*Exchange) error) func(*Exchange) error {
				return func(ex *Exchange) error {
					order = append(order, "local:before")
					err := next(ex)
					order = append(order, "local:after")
					return err
				}
			}).
			ProcessFunc(func(ex *Exchange) error {
				order = append(order, "processor")
				return nil
			}).
			Build()
		require.NoError(t, err)

		require.NoError(t, ctx.Start())
		t.Cleanup(func() { _ = ctx.Stop() })

		prod, err := ctx.GetProducer("direct:orders")
		require.NoError(t, err)
		require.NoError(t, prod.Send(NewExchange(context.Background())))

		assert.Equal(t, []string{
			"global-1:before:orders",
			"global-2:before",
			"local:before",
			"processor",
			"local:after",
			"global-2:after",
			"global-1:after:orders",
		}, order)
	})

	t.Run("applies to routes built before AddGlobalInterceptor and hot-reloaded routes", func(t *testing.T) {
		ctx := NewCamelContext()
		var seen []string
		var mu sync.Mutex

		// Built BEFORE AddGlobalInterceptor.
		_, err := ctx.CreateRouteBuilder().
			SetID("pre-existing").
			From("direct:pre").
			ProcessFunc(func(ex *Exchange) error { return nil }).
			Build()
		require.NoError(t, err)

		ctx.AddGlobalInterceptor(func(route *Route, next func(*Exchange) error) func(*Exchange) error {
			return func(ex *Exchange) error {
				mu.Lock()
				seen = append(seen, route.ID)
				mu.Unlock()
				return next(ex)
			}
		})

		require.NoError(t, ctx.Start())
		t.Cleanup(func() { _ = ctx.Stop() })

		// Hot-added route while context is running.
		hotRoute, err := ctx.CreateRouteBuilder().
			SetID("hot-route").
			From("direct:hot").
			ProcessFunc(func(ex *Exchange) error { return nil }).
			Build()
		require.NoError(t, err)
		require.NoError(t, hotRoute.Start(ctx.GetContext()))

		p1, err := ctx.GetProducer("direct:pre")
		require.NoError(t, err)
		require.NoError(t, p1.Send(NewExchange(context.Background())))

		p2, err := ctx.GetProducer("direct:hot")
		require.NoError(t, err)
		require.NoError(t, p2.Send(NewExchange(context.Background())))

		mu.Lock()
		assert.Equal(t, []string{"pre-existing", "hot-route"}, seen)
		mu.Unlock()
	})

	t.Run("direct Process without Start observes global interceptors registered before Build", func(t *testing.T) {
		ctx := NewCamelContext()
		called := false
		ctx.AddGlobalInterceptor(func(route *Route, next func(*Exchange) error) func(*Exchange) error {
			return func(ex *Exchange) error {
				called = true
				return next(ex)
			}
		})

		route, err := ctx.CreateRouteBuilder().
			SetID("unstarted").
			From("direct:unstarted").
			ProcessFunc(func(ex *Exchange) error { return nil }).
			Build()
		require.NoError(t, err)

		require.NoError(t, route.Process(NewExchange(context.Background())))
		assert.True(t, called)
	})
}

type failingStartComponent struct {
	startErr error
}

func (c *failingStartComponent) CreateEndpoint(uri string) (Endpoint, error) {
	return &failingStartEndpoint{uri: uri, startErr: c.startErr}, nil
}

type failingStartEndpoint struct {
	uri      string
	startErr error
}

func (e *failingStartEndpoint) URI() string                     { return e.uri }
func (e *failingStartEndpoint) CreateProducer() (Producer, error) { return nil, errors.New("not supported") }
func (e *failingStartEndpoint) CreateConsumer(Processor) (Consumer, error) {
	return &failingStartConsumer{startErr: e.startErr}, nil
}

type failingStartConsumer struct {
	startErr error
}

func (c *failingStartConsumer) Start(context.Context) error { return c.startErr }
func (c *failingStartConsumer) Stop() error                 { return nil }

func TestCamelContext_OnRouteStateChange(t *testing.T) {
	t.Run("emits full start and stop lifecycle transitions", func(t *testing.T) {
		ctx := NewCamelContext()

		var mu sync.Mutex
		var events []RouteStateEvent
		unsub := ctx.OnRouteStateChange(func(ev RouteStateEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		})
		defer unsub()

		// Nil listener returns safe no-op unsubscribe.
		ctx.OnRouteStateChange(nil)()

		route, err := ctx.CreateRouteBuilder().
			SetID("orders").
			From("direct:orders").
			ProcessFunc(func(ex *Exchange) error { return nil }).
			Build()
		require.NoError(t, err)
		assert.Equal(t, RouteStateStopped, route.State())

		require.NoError(t, ctx.Start())
		assert.Equal(t, RouteStateStarted, route.State())

		require.NoError(t, ctx.Stop())
		assert.Equal(t, RouteStateStopped, route.State())

		mu.Lock()
		defer mu.Unlock()
		require.Len(t, events, 4)

		assert.Equal(t, "orders", events[0].RouteID)
		assert.Equal(t, RouteStateStopped, events[0].OldState)
		assert.Equal(t, RouteStateStarting, events[0].NewState)
		assert.NoError(t, events[0].Err)
		assert.False(t, events[0].Timestamp.IsZero())

		assert.Equal(t, RouteStateStarting, events[1].OldState)
		assert.Equal(t, RouteStateStarted, events[1].NewState)
		assert.NoError(t, events[1].Err)

		assert.Equal(t, RouteStateStarted, events[2].OldState)
		assert.Equal(t, RouteStateStopping, events[2].NewState)
		assert.NoError(t, events[2].Err)

		assert.Equal(t, RouteStateStopping, events[3].OldState)
		assert.Equal(t, RouteStateStopped, events[3].NewState)
		assert.NoError(t, events[3].Err)
	})

	t.Run("emits failed transition with error on consumer start failure and rollback", func(t *testing.T) {
		ctx := NewCamelContext()
		boom := errors.New("broker unavailable")
		ctx.AddComponent("failstart", &failingStartComponent{startErr: boom})

		var mu sync.Mutex
		var events []RouteStateEvent
		ctx.OnRouteStateChange(func(ev RouteStateEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		})

		r1, err := ctx.CreateRouteBuilder().
			SetID("ok-route").
			From("direct:ok").
			ProcessFunc(func(ex *Exchange) error { return nil }).
			Build()
		require.NoError(t, err)

		r2, err := ctx.CreateRouteBuilder().
			SetID("bad-route").
			From("failstart:x").
			ProcessFunc(func(ex *Exchange) error { return nil }).
			Build()
		require.NoError(t, err)

		err = ctx.Start()
		require.Error(t, err)
		assert.ErrorIs(t, err, boom)
		assert.Equal(t, RouteStateStopped, r1.State())
		assert.Equal(t, RouteStateFailed, r2.State())

		mu.Lock()
		defer mu.Unlock()
		var failedEvent *RouteStateEvent
		for i := range events {
			if events[i].RouteID == "bad-route" && events[i].NewState == RouteStateFailed {
				ev := events[i]
				failedEvent = &ev
			}
		}
		require.NotNil(t, failedEvent)
		assert.Equal(t, RouteStateStarting, failedEvent.OldState)
		assert.ErrorIs(t, failedEvent.Err, boom)
	})

	t.Run("unsubscribe is idempotent and listener panics are recovered", func(t *testing.T) {
		ctx := NewCamelContext()
		var count int
		var mu sync.Mutex

		unsub := ctx.OnRouteStateChange(func(ev RouteStateEvent) {
			mu.Lock()
			count++
			mu.Unlock()
		})
		ctx.OnRouteStateChange(func(ev RouteStateEvent) {
			panic("listener boom")
		})

		_, err := ctx.CreateRouteBuilder().
			SetID("panic-safe").
			From("direct:panic-safe").
			ProcessFunc(func(ex *Exchange) error { return nil }).
			Build()
		require.NoError(t, err)

		require.NoError(t, ctx.Start())

		mu.Lock()
		assert.Equal(t, 2, count)
		mu.Unlock()

		// Idempotent unsubscribe prevents further notifications.
		unsub()
		unsub()

		require.NoError(t, ctx.Stop())
		mu.Lock()
		assert.Equal(t, 2, count)
		mu.Unlock()
	})
}
