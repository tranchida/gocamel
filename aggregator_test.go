package gocamel

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// StringConcatStrategy is a simple aggregation strategy that concatenates message bodies.
type StringConcatStrategy struct{}

func (s *StringConcatStrategy) Aggregate(oldExchange, newExchange *Exchange) *Exchange {
	if oldExchange == nil {
		return newExchange
	}

	oldBody := ""
	if b, ok := oldExchange.GetIn().GetBody().(string); ok {
		oldBody = b
	}

	newBody := ""
	if b, ok := newExchange.GetIn().GetBody().(string); ok {
		newBody = b
	}

	oldExchange.GetIn().SetBody(oldBody + "," + newBody)
	return oldExchange
}

func TestAggregator_CompletionTimeoutContinuesRoute(t *testing.T) {
	camelCtx := NewCamelContext()
	camelCtx.AddComponent("direct", NewDirectComponent())

	repo := NewMemoryAggregationRepository()
	aggregator := NewAggregator(
		func(exchange *Exchange) string {
			key, _ := exchange.GetHeaderAsString("group")
			return key
		},
		&StringConcatStrategy{},
		repo,
	).SetCompletionSize(10).SetCompletionTimeout(20 * time.Millisecond)

	received := make(chan *Exchange, 1)
	route, err := camelCtx.CreateRouteBuilder().
		From("direct:timeout").
		Aggregate(aggregator).
		ProcessFunc(func(exchange *Exchange) error {
			received <- exchange
			return nil
		}).
		Build()
	require.NoError(t, err)
	require.NoError(t, route.Start(context.Background()))
	t.Cleanup(func() { require.NoError(t, route.Stop()) })

	endpoint, err := camelCtx.CreateEndpoint("direct:timeout")
	require.NoError(t, err)
	producer, err := endpoint.CreateProducer()
	require.NoError(t, err)

	exchangeContext, cancelExchange := context.WithCancel(context.Background())
	exchange := NewExchange(exchangeContext)
	exchange.SetHeader("group", "A")
	exchange.SetBody("only-message")
	// The incomplete group ends the aggregating route only: the direct:
	// caller sees a success, not the internal stop signal.
	err = producer.Send(exchange)
	require.NoError(t, err)
	cancelExchange() // timeout completion must use the longer-lived route context

	select {
	case completed := <-received:
		assert.Equal(t, "only-message", completed.GetIn().GetBody())
		assert.NoError(t, completed.Context.Err())
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for aggregated exchange to continue downstream")
	}

	stored, err := repo.Get(context.Background(), "A")
	require.NoError(t, err)
	assert.Nil(t, stored)
}

func TestAggregator_CompletionSize(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryAggregationRepository()
	strategy := &StringConcatStrategy{}

	correlationExpr := func(exchange *Exchange) string {
		if key, ok := exchange.GetHeader("group"); ok {
			return fmt.Sprintf("%v", key)
		}
		return "default"
	}

	aggregator := NewAggregator(correlationExpr, strategy, repo).SetCompletionSize(3)

	// Exchange 1
	ex1 := NewExchange(ctx)
	ex1.GetIn().SetHeader("group", "A")
	ex1.GetIn().SetBody("msg1")

	err := aggregator.Process(ex1)
	assert.ErrorIs(t, err, ErrStopRouting, "First message should stop routing")

	// Verify in repo
	savedEx, err := repo.Get(ctx, "A")
	assert.NoError(t, err)
	assert.NotNil(t, savedEx)
	assert.Equal(t, "msg1", savedEx.GetIn().GetBody())

	// Exchange 2
	ex2 := NewExchange(ctx)
	ex2.GetIn().SetHeader("group", "A")
	ex2.GetIn().SetBody("msg2")

	err = aggregator.Process(ex2)
	assert.ErrorIs(t, err, ErrStopRouting, "Second message should stop routing")

	// Verify in repo
	savedEx, err = repo.Get(ctx, "A")
	assert.NoError(t, err)
	assert.NotNil(t, savedEx)
	assert.Equal(t, "msg1,msg2", savedEx.GetIn().GetBody())

	// Exchange 3 (completes)
	ex3 := NewExchange(ctx)
	ex3.GetIn().SetHeader("group", "A")
	ex3.GetIn().SetBody("msg3")

	err = aggregator.Process(ex3)
	assert.NoError(t, err, "Third message should complete aggregation and continue routing")

	// Verify that ex3 now contains the aggregated result
	assert.Equal(t, "msg1,msg2,msg3", ex3.GetIn().GetBody())

	// Verify repo is empty for this key
	savedEx, err = repo.Get(ctx, "A")
	assert.NoError(t, err)
	assert.Nil(t, savedEx, "Repository should be cleared after completion")
}

func TestAggregator_RequiresCompletionCondition(t *testing.T) {
	agg := NewAggregator(
		func(*Exchange) string { return "k" },
		&StringConcatStrategy{},
		NewMemoryAggregationRepository(),
	)
	err := agg.Process(NewExchange(context.Background()))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "completion condition")
}

type nilReturningStrategy struct{}

func (nilReturningStrategy) Aggregate(*Exchange, *Exchange) *Exchange { return nil }

type errAggRepo struct {
	getErr    error
	addErr    error
	removeErr error
	stored    *Exchange
}

func (r *errAggRepo) Add(_ context.Context, _ string, ex *Exchange) error {
	if r.addErr != nil {
		return r.addErr
	}
	r.stored = ex
	return nil
}

func (r *errAggRepo) Get(_ context.Context, _ string) (*Exchange, error) {
	if r.getErr != nil {
		return nil, r.getErr
	}
	return r.stored, nil
}

func (r *errAggRepo) Remove(_ context.Context, _ string) error {
	if r.removeErr != nil {
		return r.removeErr
	}
	r.stored = nil
	return nil
}

func TestAggregator_ValidatorNilStrategyKeyLocksCleanupAndStandaloneStop(t *testing.T) {
	t.Run("Validate checks expression, strategy, and repository", func(t *testing.T) {
		var typedNilStrategy AggregationStrategy = (*StringConcatStrategy)(nil)
		var typedNilRepo AggregationRepository = (*MemoryAggregationRepository)(nil)

		for _, agg := range []*Aggregator{
			nil,
			NewAggregator(nil, &StringConcatStrategy{}, NewMemoryAggregationRepository()).SetCompletionSize(2),
			NewAggregator(func(*Exchange) string { return "k" }, nil, NewMemoryAggregationRepository()).SetCompletionSize(2),
			NewAggregator(func(*Exchange) string { return "k" }, typedNilStrategy, NewMemoryAggregationRepository()).SetCompletionSize(2),
			NewAggregator(func(*Exchange) string { return "k" }, &StringConcatStrategy{}, nil).SetCompletionSize(2),
			NewAggregator(func(*Exchange) string { return "k" }, &StringConcatStrategy{}, typedNilRepo).SetCompletionSize(2),
		} {
			require.Error(t, agg.Validate())
		}
	})

	t.Run("nil return from AggregationStrategy fails safely without panic and cleans keyLocks", func(t *testing.T) {
		agg := NewAggregator(
			func(*Exchange) string { return "nil-key" },
			nilReturningStrategy{},
			NewMemoryAggregationRepository(),
		).SetCompletionSize(2)

		var err error
		require.NotPanics(t, func() {
			err = agg.Process(NewExchange(context.Background()))
		})
		require.Error(t, err)
		_, loaded := agg.keyLocks.Load("nil-key")
		assert.False(t, loaded, "keyLocks entry must be cleaned up when strategy returns nil")
	})

	t.Run("repo errors and empty timeout clean keyLocks", func(t *testing.T) {
		repoErr := errors.New("repo boom")
		aggGetErr := NewAggregator(
			func(*Exchange) string { return "get-err" },
			&StringConcatStrategy{},
			&errAggRepo{getErr: repoErr},
		).SetCompletionSize(2)
		require.ErrorIs(t, aggGetErr.Process(NewExchange(context.Background())), repoErr)
		_, loaded := aggGetErr.keyLocks.Load("get-err")
		assert.False(t, loaded, "keyLocks must not leak on Get error")

		aggAddErr := NewAggregator(
			func(*Exchange) string { return "add-err" },
			&StringConcatStrategy{},
			&errAggRepo{addErr: repoErr},
		).SetCompletionSize(2)
		require.ErrorIs(t, aggAddErr.Process(NewExchange(context.Background())), repoErr)
		_, loaded = aggAddErr.keyLocks.Load("add-err")
		assert.False(t, loaded, "keyLocks must not leak on Add error")

		memRepo := NewMemoryAggregationRepository()
		aggTimeout := NewAggregator(
			func(*Exchange) string { return "empty-timeout" },
			&StringConcatStrategy{},
			memRepo,
		).SetCompletionSize(2).SetCompletionTimeout(20 * time.Millisecond)
		t.Cleanup(func() { _ = aggTimeout.Stop() })
		require.ErrorIs(t, aggTimeout.Process(NewExchange(context.Background())), ErrStopRouting)
		// Remove key out-of-band so timeout observes stored == nil (empty timeout).
		require.NoError(t, memRepo.Remove(context.Background(), "empty-timeout"))
		assert.Eventually(t, func() bool {
			_, ok := aggTimeout.keyLocks.Load("empty-timeout")
			return !ok
		}, time.Second, 5*time.Millisecond, "keyLocks must be cleaned up on empty timeout")
	})

	t.Run("standalone Stop cancels pending completion timeout promptly", func(t *testing.T) {
		agg := NewAggregator(
			func(*Exchange) string { return "standalone-k" },
			&StringConcatStrategy{},
			NewMemoryAggregationRepository(),
		).SetCompletionSize(5).SetCompletionTimeout(10 * time.Second)

		require.ErrorIs(t, agg.Process(NewExchange(context.Background())), ErrStopRouting)

		stopDone := make(chan error, 1)
		go func() {
			stopDone <- agg.Stop()
		}()
		select {
		case err := <-stopDone:
			require.NoError(t, err)
		case <-time.After(time.Second):
			t.Fatal("standalone agg.Stop() hung waiting for 10s completion timeout")
		}
	})
}

// flakyAggregationRepository fails a given number of Get and Remove calls once
// armed.
type flakyAggregationRepository struct {
	AggregationRepository
	getFailures, removeFailures atomic.Int32
}

func (r *flakyAggregationRepository) Get(ctx context.Context, key string) (*Exchange, error) {
	if r.getFailures.Add(-1) >= 0 {
		return nil, errors.New("database is restarting")
	}
	return r.AggregationRepository.Get(ctx, key)
}

func (r *flakyAggregationRepository) Remove(ctx context.Context, key string) error {
	if r.removeFailures.Add(-1) >= 0 {
		return errors.New("database is restarting")
	}
	return r.AggregationRepository.Remove(ctx, key)
}

func TestAggregator_TimeoutCompletionSurvivesRepositoryErrors(t *testing.T) {
	repo := &flakyAggregationRepository{AggregationRepository: NewMemoryAggregationRepository()}
	completed := make(chan *Exchange, 2)
	agg := NewAggregator(func(*Exchange) string { return "k" }, keepLatest{}, repo).
		SetCompletionTimeout(20 * time.Millisecond)
	agg.configureTimeout(context.Background(), ProcessorFunc(func(ex *Exchange) error {
		completed <- ex
		return nil
	}))
	t.Cleanup(func() { _ = agg.Stop() })

	ex := NewExchange(context.Background())
	ex.GetIn().SetBody("payload")
	require.ErrorIs(t, agg.Process(ex), ErrStopRouting)
	repo.getFailures.Store(2)
	repo.removeFailures.Store(1)

	select {
	case got := <-completed:
		assert.Equal(t, "payload", got.GetIn().GetBody())
	case <-time.After(5 * time.Second):
		t.Fatal("the group was never completed after a transient repository error")
	}
	// The key state is released once the group is complete.
	_, held := agg.keyLocks.Load("k")
	assert.False(t, held)
	select {
	case <-completed:
		t.Fatal("the group was completed twice")
	case <-time.After(100 * time.Millisecond):
	}
}

type keepLatest struct{}

func (keepLatest) Aggregate(_, newExchange *Exchange) *Exchange { return newExchange }
