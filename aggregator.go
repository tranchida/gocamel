package gocamel

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Aggregator is a Processor that implements the Aggregator EIP.
// It collects and stores messages, then aggregates them until a completion condition is met.
//
// Completion can be triggered by:
//   - CompletionSize: a fixed number of messages per correlation key
//   - CompletionTimeout: a maximum wait time after the first message for a key
//   - CompletionPredicate: an arbitrary function evaluated on the aggregated exchange
//
// At least one completion condition must be set.
type Aggregator struct {
	CorrelationExpression func(*Exchange) string
	AggregationStrategy   AggregationStrategy
	AggregationRepository AggregationRepository
	CompletionSize        int
	CompletionTimeout     time.Duration
	CompletionPredicate   func(*Exchange) bool

	// keyLocks provides per-correlation-key mutual exclusion to avoid serialising
	// unrelated keys while still preventing races within a single key.
	keyLocks sync.Map // map[string]*keyState

	// lifecycleMu coordinates timeout goroutines with Route.Stop. A configured
	// timeout resumes at the processor immediately following this Aggregator.
	lifecycleMu       sync.Mutex
	timeoutContext    context.Context
	timeoutCancel     context.CancelFunc
	timeoutProcessor  Processor
	timeoutConfigured bool
	timeoutActive     bool
	timeoutWG         sync.WaitGroup
}

// keyState holds the per-key mutex and a generation counter.
// gen is incremented each time a new group starts; timeout goroutines compare
// against it to avoid expiring a group that was replaced by a newer one.
type keyState struct {
	mu       sync.Mutex
	gen      uint64
	pending  bool
	timeouts int
}

// NewAggregator creates a new Aggregator processor.
func NewAggregator(
	correlationExpr func(*Exchange) string,
	strategy AggregationStrategy,
	repo AggregationRepository,
) *Aggregator {
	return &Aggregator{
		CorrelationExpression: correlationExpr,
		AggregationStrategy:   strategy,
		AggregationRepository: repo,
	}
}

// SetCompletionSize sets the number of messages required to complete the aggregation.
func (a *Aggregator) SetCompletionSize(size int) *Aggregator {
	a.CompletionSize = size
	return a
}

// SetCompletionTimeout sets the maximum duration after the first message of a group before
// the group is forcibly completed and emitted, even if CompletionSize is not reached.
// A background goroutine is started per key upon first arrival.
func (a *Aggregator) SetCompletionTimeout(d time.Duration) *Aggregator {
	a.CompletionTimeout = d
	return a
}

// SetCompletionPredicate sets an arbitrary predicate evaluated on the aggregated exchange
// after each merge. When it returns true the group is completed and emitted.
func (a *Aggregator) SetCompletionPredicate(pred func(*Exchange) bool) *Aggregator {
	a.CompletionPredicate = pred
	return a
}

// lockForKey returns the per-key state, creating it on first use, and locks it.
//
// The load/lock pair is retried until the state is still the one registered for
// the key after the lock is acquired. Removing a keyState on completion
// (emitLocked, runTimeout) would otherwise let one goroutine wait on a retired
// state while another creates a fresh one, leaving two goroutines operating on
// the same correlation key under two different mutexes — and therefore racing
// on the aggregation repository.
func (a *Aggregator) lockForKey(key string) *keyState {
	for {
		st, _ := a.keyLocks.LoadOrStore(key, &keyState{})
		state := st.(*keyState)
		state.mu.Lock()

		current, ok := a.keyLocks.Load(key)
		if ok && current.(*keyState) == state {
			return state
		}
		// The state was retired while we waited; drop it and take the new one.
		state.mu.Unlock()
	}
}

func (a *Aggregator) Validate() error {
	if a == nil {
		return fmt.Errorf("aggregator: processor is nil")
	}
	if a.CorrelationExpression == nil {
		return fmt.Errorf("aggregator: correlation expression must not be nil")
	}
	if isNilValue(a.AggregationStrategy) {
		return fmt.Errorf("aggregator: aggregation strategy must not be nil")
	}
	if isNilValue(a.AggregationRepository) {
		return fmt.Errorf("aggregator: aggregation repository must not be nil")
	}
	if a.CompletionSize <= 0 && a.CompletionTimeout <= 0 && a.CompletionPredicate == nil {
		return fmt.Errorf("aggregator: at least one completion condition is required (size, timeout, or predicate)")
	}
	return nil
}

func (a *Aggregator) Process(exchange *Exchange) error {
	if err := a.Validate(); err != nil {
		return err
	}
	if exchange == nil {
		return fmt.Errorf("aggregator: exchange must not be nil")
	}
	ctx := exchange.Context
	if ctx == nil {
		ctx = context.Background()
	}

	key := a.CorrelationExpression(exchange)
	if key == "" {
		return fmt.Errorf("correlation key evaluated to empty string")
	}

	st := a.lockForKey(key) // returns with st.mu held
	defer st.mu.Unlock()

	isFirstMessage, err := a.processLocked(ctx, key, exchange, st)

	// Start the timeout goroutine on the first message for this key.
	if isFirstMessage && a.CompletionTimeout > 0 && errors.Is(err, ErrStopRouting) {
		a.startTimeout(key, ctx, st.gen, st)
	}
	return err
}

// processLocked performs aggregation while the per-key lock is held.
// Returns (isFirstMessage, error).
func (a *Aggregator) processLocked(ctx context.Context, key string, exchange *Exchange, st *keyState) (bool, error) {
	oldExchange, err := a.AggregationRepository.Get(ctx, key)
	if err != nil {
		if !st.pending && st.timeouts == 0 {
			a.keyLocks.CompareAndDelete(key, st)
		}
		return false, fmt.Errorf("failed to get exchange from repository: %w", err)
	}

	isFirst := oldExchange == nil
	if isFirst {
		st.gen++ // new group started; invalidates any pending timeout for the previous group
	} else {
		st.pending = true
	}

	aggregatedExchange := a.AggregationStrategy.Aggregate(oldExchange, exchange)
	if aggregatedExchange == nil {
		if !st.pending && st.timeouts == 0 {
			a.keyLocks.CompareAndDelete(key, st)
		}
		return isFirst, fmt.Errorf("aggregator: aggregation strategy returned nil exchange")
	}

	count := 1
	if !isFirst {
		if c, ok := oldExchange.GetPropertyAsInt(CamelAggregatorSize); ok {
			count = c + 1
		} else {
			count = 2
		}
	}
	aggregatedExchange.SetProperty(CamelAggregatorSize, count)

	completed := false
	if a.CompletionSize > 0 && count >= a.CompletionSize {
		completed = true
	}
	if !completed && a.CompletionPredicate != nil && a.CompletionPredicate(aggregatedExchange) {
		completed = true
	}

	if completed {
		return isFirst, a.emitLocked(ctx, key, aggregatedExchange, exchange, st)
	}

	if err := a.AggregationRepository.Add(ctx, key, aggregatedExchange); err != nil {
		if !st.pending && st.timeouts == 0 {
			a.keyLocks.CompareAndDelete(key, st)
		}
		return isFirst, fmt.Errorf("failed to add exchange to repository: %w", err)
	}
	st.pending = true

	return isFirst, ErrStopRouting
}

// emitLocked removes the group from the repository and copies the aggregated state
// onto the current exchange so it continues through the route.
func (a *Aggregator) emitLocked(ctx context.Context, key string, aggregated, current *Exchange, st *keyState) error {
	if err := a.AggregationRepository.Remove(ctx, key); err != nil {
		if st.timeouts == 0 {
			a.keyLocks.CompareAndDelete(key, st)
		}
		return fmt.Errorf("failed to remove exchange from repository: %w", err)
	}
	st.pending = false
	st.gen++ // invalidate the timeout belonging to the completed group
	a.keyLocks.CompareAndDelete(key, st)

	publishAggregatedResult(current, aggregated)
	return nil
}

// configureTimeout associates timeout completions with the remainder of a
// running route. It is intentionally internal: the route owns this lifecycle.
func (a *Aggregator) configureTimeout(ctx context.Context, processor Processor) {
	if ctx == nil {
		ctx = context.Background()
	}

	a.lifecycleMu.Lock()
	a.timeoutContext, a.timeoutCancel = context.WithCancel(ctx)
	a.timeoutProcessor = processor
	a.timeoutConfigured = true
	a.timeoutActive = true
	timeoutCtx := a.timeoutContext
	a.lifecycleMu.Unlock()

	a.restoreTimeouts(timeoutCtx)
}

// restoreTimeouts re-arms the completion timeout of the groups the repository
// already holds when the route starts. A timeout is only started by the first
// message of a group, so a group left pending by a previous run (a stopped
// route, or a persistent repository across a process restart) would otherwise
// never expire. As in Apache Camel, a restored group gets a full
// CompletionTimeout from the restart.
func (a *Aggregator) restoreTimeouts(ctx context.Context) {
	repo, ok := a.AggregationRepository.(ListableAggregationRepository)
	if !ok || a.CompletionTimeout <= 0 {
		return
	}
	keys, err := repo.Keys(ctx)
	if err != nil {
		LogWarn("Aggregator: failed to list pending groups; their completion timeout is not restored", "error", err)
		return
	}
	for _, key := range keys {
		st := a.lockForKey(key)
		st.pending = true
		gen := st.gen
		a.startTimeout(key, ctx, gen, st)
		st.mu.Unlock()
	}
}

func (a *Aggregator) startTimeout(key string, fallback context.Context, gen uint64, st *keyState) {
	a.lifecycleMu.Lock()
	if a.timeoutConfigured && !a.timeoutActive {
		a.lifecycleMu.Unlock()
		return
	}
	if a.timeoutContext == nil {
		base := context.Background()
		if fallback != nil {
			base = context.WithoutCancel(fallback)
		}
		a.timeoutContext, a.timeoutCancel = context.WithCancel(base)
	}
	ctx := a.timeoutContext
	processor := a.timeoutProcessor
	st.timeouts++
	a.timeoutWG.Add(1)
	a.lifecycleMu.Unlock()

	go func() {
		defer a.timeoutWG.Done()
		a.runTimeout(key, ctx, gen, st, processor)
	}()
}

// takeExpiredGroup removes the group a timeout was started for from the
// repository and returns it. The exchange is nil when there is nothing left to
// complete. done is false when the repository failed: the group is still
// stored, st.timeouts still counts the caller, and the call can be repeated.
func (a *Aggregator) takeExpiredGroup(ctx context.Context, key string, gen uint64, st *keyState) (stored *Exchange, done bool, err error) {
	st.mu.Lock()
	defer st.mu.Unlock()

	if st.gen == gen { // otherwise a newer group has started for this key; leave it alone
		stored, err = a.AggregationRepository.Get(ctx, key)
		if err != nil {
			return nil, false, fmt.Errorf("failed to get the group: %w", err)
		}
		if stored != nil {
			if err := a.AggregationRepository.Remove(ctx, key); err != nil {
				return nil, false, fmt.Errorf("failed to remove the group: %w", err)
			}
			st.gen++
		}
		st.pending = false
	}
	st.timeouts--
	if !st.pending && st.timeouts == 0 {
		a.keyLocks.CompareAndDelete(key, st)
	}
	return stored, true, nil
}

// Stop cancels pending completion timeouts and waits for callbacks that have
// already started. A later Route.Start configures the Aggregator again.
func (a *Aggregator) Stop() error {
	a.lifecycleMu.Lock()
	a.timeoutConfigured = true
	a.timeoutActive = false
	cancel := a.timeoutCancel
	a.timeoutCancel = nil
	a.timeoutContext = nil
	a.timeoutProcessor = nil
	a.lifecycleMu.Unlock()

	if cancel != nil {
		cancel()
	}
	a.timeoutWG.Wait()
	return nil
}

// Delays before a timeout completion that failed because of its repository is
// attempted again.
const (
	aggregatorTimeoutRetryMin = time.Second
	aggregatorTimeoutRetryMax = 30 * time.Second
)

// runTimeout waits for CompletionTimeout then forces completion of the group if still pending.
// gen is matched against st.gen to ensure we only expire the group we were started for;
// if a newer group has started with the same key in the meantime, we bail out.
//
// A repository error (a database restart for instance) must not cost the group
// its only completion trigger: the attempt is repeated, with a growing delay,
// until it succeeds or the route stops.
func (a *Aggregator) runTimeout(key string, ctx context.Context, gen uint64, st *keyState, processor Processor) {
	if ctx == nil {
		ctx = context.Background()
	}

	timer := time.NewTimer(a.CompletionTimeout)
	defer timer.Stop()
	retryDelay := min(a.CompletionTimeout, aggregatorTimeoutRetryMin)
	var stored *Exchange
	for {
		select {
		case <-timer.C:
		case <-ctx.Done():
			st.mu.Lock()
			st.timeouts--
			if !st.pending && st.timeouts == 0 {
				a.keyLocks.CompareAndDelete(key, st)
			}
			st.mu.Unlock()
			return
		}

		var done bool
		var err error
		stored, done, err = a.takeExpiredGroup(ctx, key, gen, st)
		if done {
			break
		}
		LogWarn("Aggregator timeout: repository error, the completion will be retried",
			"key", key, "retry_in", retryDelay, "error", err)
		timer.Reset(retryDelay)
		retryDelay = min(retryDelay*2, aggregatorTimeoutRetryMax)
	}
	if stored == nil {
		return
	}

	// The originating exchange may come from a short-lived request context
	// (for example an HTTP consumer). Timeout completion belongs to the route
	// lifecycle, so downstream work must use the timeout's route context.
	stored.Context = ctx
	var procErr error
	if processor != nil {
		procErr = safeProcess(func() error { return processor.Process(stored) })
		if procErr != nil && !errors.Is(procErr, ErrStopRouting) {
			LogError("Aggregator timeout: downstream processing failed",
				"key", key,
				"exchange_id", stored.ID,
				"error", procErr,
			)
		}
	}
	_ = CompleteExchange(stored, procErr)
	LogDebug("Aggregator timeout: group completed",
		"key", key,
		"exchange_id", stored.ID,
		"size", stored.GetPropertyOrDefault(CamelAggregatorSize, 0),
	)
}
