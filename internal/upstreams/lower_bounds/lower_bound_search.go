package lower_bounds

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/failsafe-go/failsafe-go"
	"github.com/failsafe-go/failsafe-go/retrypolicy"
	"github.com/rs/zerolog/log"
	"github.com/samber/lo"
)

const (
	defaultLowerBoundSearchRetryAttempts  = 30
	defaultLowerBoundSearchRetryBaseDelay = 1 * time.Second
	defaultLowerBoundSearchRetryMaxDelay  = 1 * time.Minute
)

type LowerBoundProbe func(ctx context.Context, height int64) (bool, error)

type LowerBoundLatestHeightFetcher func(ctx context.Context) (int64, error)

type boundRange struct {
	left    int64
	right   int64
	current int64
	found   bool
}

type LowerBoundSearchCalculator struct {
	UpstreamId    string
	MainBoundType protocol.LowerBoundType

	allSupportedTypes []protocol.LowerBoundType
	period            time.Duration

	maxOffset int

	retryAttempts  int
	retryBaseDelay time.Duration
	retryMaxDelay  time.Duration

	// retest makes the searches split at the main type's bound in use first, so they can also go down
	retest bool
}

func NewLowerBoundSearchCalculator(
	upstreamId string,
	boundType protocol.LowerBoundType,
	period time.Duration,
) *LowerBoundSearchCalculator {
	return NewLowerBoundSearchCalculatorWithOffset(upstreamId, boundType, []protocol.LowerBoundType{boundType}, period, 0)
}

func NewLowerBoundSearchCalculatorWithSupportedTypes(
	upstreamId string,
	boundType protocol.LowerBoundType,
	allSupportedTypes []protocol.LowerBoundType,
	period time.Duration,
) *LowerBoundSearchCalculator {
	return NewLowerBoundSearchCalculatorWithOffset(upstreamId, boundType, allSupportedTypes, period, 0)
}

func NewLowerBoundSearchCalculatorWithOffset(
	upstreamId string,
	boundType protocol.LowerBoundType,
	allSupportedTypes []protocol.LowerBoundType,
	period time.Duration,
	maxOffset int,
) *LowerBoundSearchCalculator {
	return &LowerBoundSearchCalculator{
		UpstreamId:        upstreamId,
		MainBoundType:     boundType,
		period:            period,
		maxOffset:         maxOffset,
		retryAttempts:     defaultLowerBoundSearchRetryAttempts,
		retryBaseDelay:    defaultLowerBoundSearchRetryBaseDelay,
		retryMaxDelay:     defaultLowerBoundSearchRetryMaxDelay,
		allSupportedTypes: allSupportedTypes,
	}
}

// Retesting makes the searches re-test the main type's bound in use. Set it at construction.
func (c *LowerBoundSearchCalculator) Retesting() *LowerBoundSearchCalculator {
	c.retest = true
	return c
}

// RetestedBound is the bound the searches split at first: the main type's bound in use, a live one
// included. It is 0 when the calculator doesn't re-test or that type is configured by hand.
func (c *LowerBoundSearchCalculator) RetestedBound(current protocol.CurrentLowerBounds) int64 {
	if !c.retest {
		return 0
	}
	return current.Bound(c.MainBoundType)
}

// startBound is where a search that only goes up starts: the main type's bound in use, or the bound
// of another type this calculator reports when the main one is configured by hand.
func (c *LowerBoundSearchCalculator) startBound(current protocol.CurrentLowerBounds) int64 {
	if bound := current.Bound(c.MainBoundType); bound > 0 {
		return bound
	}
	for _, boundType := range c.allSupportedTypes {
		if bound := current.Bound(boundType); bound > 0 {
			return bound
		}
	}
	return 0
}

func (c *LowerBoundSearchCalculator) DetectLowerBound(
	ctx context.Context,
	current protocol.CurrentLowerBounds,
	fetchLatestHeight LowerBoundLatestHeightFetcher,
	probe LowerBoundProbe,
) ([]protocol.LowerBoundData, error) {
	latest, err := c.withRetryLatestHeight(ctx, fetchLatestHeight)
	if err != nil {
		return nil, fmt.Errorf("cannot fetch latest height for upstream '%s': %w", c.UpstreamId, err)
	}
	if latest <= 0 {
		return nil, fmt.Errorf("upstream '%s' returned non-positive latest height %d", c.UpstreamId, latest)
	}

	hasData := func(height int64) bool {
		available, err := c.withRetryProbe(ctx, height, probe)
		return err == nil && available
	}

	start := c.startBound(current)

	var bound int64
	if c.maxOffset > 0 {
		bound, err = c.detectWithOffset(start, latest, hasData)
	} else {
		bound, err = c.detectPlain(start, c.RetestedBound(current), latest, hasData)
	}
	if err != nil {
		return nil, err
	}
	// once the context is cancelled every probe fails, so the search ends on the last block
	// it confirmed, which is too high: that is not a verdict and must not be published
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	return c.lowerBoundResults(bound), nil
}

// ContiguousProbeResult is a probe verdict for DetectContiguousLowerBound. ProbeEmpty means the
// block has nothing to check (e.g. no transactions), which says nothing about the data.
type ContiguousProbeResult int

const (
	ProbeMiss ContiguousProbeResult = iota
	ProbeHit
	ProbeEmpty
)

type ContiguousLowerBoundProbe func(ctx context.Context, height int64) (ContiguousProbeResult, error)

// contiguousInitialStep is the first gallop step below the head, doubled after every hit.
const contiguousInitialStep = 1024

// DetectContiguousLowerBound returns the start of the contiguous data range that ends at the head:
// the lowest block b such that every probe in [b, latest] found data. It gallops down from the
// head until a probe misses, then bisects between the miss and the last hit.
//
// Unlike the searches from genesis it never trusts a single old block. A node that keeps early
// history plus a recent window (reth with pruned receipts) has a gap in between: re-checking the
// bound in use or bisecting from 0 lands in the early part and reports 1, while the gap stops the
// gallop here. A ProbeEmpty block moves the probe up to maxOffset blocks left; a run of only empty
// blocks counts as a hit. A probe that keeps failing after retries counts as a miss.
func (c *LowerBoundSearchCalculator) DetectContiguousLowerBound(
	ctx context.Context,
	current protocol.CurrentLowerBounds,
	fetchLatestHeight LowerBoundLatestHeightFetcher,
	probe ContiguousLowerBoundProbe,
) ([]protocol.LowerBoundData, error) {
	return c.DetectContiguousLowerBoundWithOffset(ctx, current, fetchLatestHeight, probe, c.maxOffset)
}

// DetectContiguousLowerBoundWithOffset is DetectContiguousLowerBound with the caller's maxOffset
// instead of the calculator's. It serves a detector built with maxOffset 0, which selects the
// plain search in DetectLowerBound, while its contiguous probe returns ProbeEmpty.
func (c *LowerBoundSearchCalculator) DetectContiguousLowerBoundWithOffset(
	ctx context.Context,
	current protocol.CurrentLowerBounds,
	fetchLatestHeight LowerBoundLatestHeightFetcher,
	probe ContiguousLowerBoundProbe,
	maxOffset int,
) ([]protocol.LowerBoundData, error) {
	latest, err := c.withRetryLatestHeight(ctx, fetchLatestHeight)
	if err != nil {
		return nil, fmt.Errorf("cannot fetch latest height for upstream '%s': %w", c.UpstreamId, err)
	}
	if latest <= 0 {
		return nil, fmt.Errorf("upstream '%s' returned non-positive latest height %d", c.UpstreamId, latest)
	}

	// hitNear is the block at or just left of height where data was found
	hitNear := func(height int64) (int64, bool) {
		for block, left := height, maxOffset; block >= 1; block, left = block-1, left-1 {
			result, err := c.withRetryContiguousProbe(ctx, block, probe)
			if err != nil || result == ProbeMiss {
				return 0, false
			}
			if result == ProbeHit {
				return block, true
			}
			if left == 0 {
				return height, true
			}
		}
		return height, true
	}

	good := latest
	missing := int64(0)
	// no data right below the bound in use: the gallop stops there, it can't jump over that hole
	floor := int64(0)
	if retested := c.RetestedBound(current); retested > 1 && retested <= latest {
		if _, ok := hitNear(retested - 1); !ok {
			floor = retested - 1
		}
	}
	for step := int64(contiguousInitialStep); good > 1; step *= 2 {
		next := max(1, good-step)
		if next <= floor {
			missing = floor
			break
		}
		hit, ok := hitNear(next)
		if !ok {
			missing = next
			break
		}
		good = hit
	}
	// invariant: no data at missing, data at good
	for missing > 0 && good-missing > 1 {
		middle := missing + (good-missing)/2
		if hit, ok := hitNear(middle); ok && hit > missing {
			good = hit
		} else {
			missing = middle
		}
	}

	return c.lowerBoundResults(good), nil
}

func (c *LowerBoundSearchCalculator) withRetryContiguousProbe(ctx context.Context, height int64, probe ContiguousLowerBoundProbe) (ContiguousProbeResult, error) {
	message := fmt.Sprintf("unable to get data on block %d to calculate lower bounds for upstream '%s'", height, c.UpstreamId)
	retryPolicy := createLowerBoundSearchRetryPolicy[ContiguousProbeResult](c.retryAttempts, c.retryBaseDelay, c.retryMaxDelay, message, c.allSupportedTypes)
	return failsafe.With(retryPolicy).WithContext(ctx).Get(func() (ContiguousProbeResult, error) {
		return probe(ctx, height)
	})
}

func (c *LowerBoundSearchCalculator) SupportedTypes() []protocol.LowerBoundType {
	return c.allSupportedTypes
}

// SetSearchRetryPolicy overrides the retry behavior applied to each probe and latest-height fetch.
// Production relies on the defaults; this exists mainly to let tests run with negligible backoff.
func (c *LowerBoundSearchCalculator) SetSearchRetryPolicy(attempts int, baseDelay, maxDelay time.Duration) {
	c.retryAttempts = attempts
	c.retryBaseDelay = baseDelay
	c.retryMaxDelay = maxDelay
}

// LowerBoundResults builds the fanned-out result set for an externally determined
// bound (e.g. a gold-bound short-circuit), reusing the same per-supported-type
// expansion the search uses.
func (c *LowerBoundSearchCalculator) LowerBoundResults(bound int64) []protocol.LowerBoundData {
	return c.lowerBoundResults(bound)
}

func (c *LowerBoundSearchCalculator) lowerBoundResults(bound int64) []protocol.LowerBoundData {
	results := make([]protocol.LowerBoundData, 0, len(c.allSupportedTypes))
	if len(c.allSupportedTypes) == 0 {
		return []protocol.LowerBoundData{protocol.NewLowerBoundDataNow(bound, c.MainBoundType)}
	}
	for _, boundType := range c.allSupportedTypes {
		results = append(results, protocol.NewLowerBoundDataNow(bound, boundType))
	}
	return results
}

func (c *LowerBoundSearchCalculator) Period() time.Duration {
	return c.period
}

func (c *LowerBoundSearchCalculator) initialRange(start, latest int64) boundRange {
	return boundRange{left: max(0, start), right: latest, current: 0}
}

func (c *LowerBoundSearchCalculator) detectPlain(start, retested, latest int64, hasData func(int64) bool) (int64, error) {
	// No shortcut that re-confirms the bound in use (dshackle's plain search behaves the same): data
	// availability is not always contiguous. coreth keeps state only for the last ~32 blocks but persists
	// the trie of every commit-interval block forever, so a bound that landed on such a block
	// would be re-confirmed every cycle while the real window drifts thousands of blocks away.
	// The search still starts from the bound in use (bounds only move up), so steady-state cost
	// is log2(latest-start) probes per cycle.
	state := c.initialRange(start, latest)
	if retested > 1 && retested <= latest {
		// re-test: the first split is at the bound in use, not the middle; the block below it picks the side,
		// so a bound from a failed request is checked and the bound can also go down
		if hasData(retested - 1) {
			state = boundRange{left: 0, right: retested - 2, current: retested - 1}
		} else {
			state = boundRange{left: retested, right: latest}
		}
	}
	for !state.found {
		if state.left > state.right {
			converged, err := c.converge(state, hasData)
			if err != nil {
				return 0, err
			}
			state = converged
			continue
		}

		middle := state.left + (state.right-state.left)/2
		if hasData(middle) {
			state = boundRange{left: state.left, right: middle - 1, current: middle}
		} else {
			state = boundRange{left: middle + 1, right: state.right, current: state.current}
		}
	}
	return state.current, nil
}

// detectWithOffset ports RecursiveLowerBound.recursiveDetectLowerBoundWithOffset: it first
// re-checks the bound in use, then binary-searches with shiftLeftAndSearch to tolerate sporadic
// missing blocks below a probed middle.
func (c *LowerBoundSearchCalculator) detectWithOffset(start, latest int64, hasData func(int64) bool) (int64, error) {
	// First, try to confirm the bound in use to avoid a full re-search.
	if start > 0 && hasData(start) {
		return start, nil
	}

	visited := make(map[int64]struct{})
	state := c.initialRange(start, latest)
	for !state.found {
		if state.left > state.right {
			converged, err := c.converge(state, hasData)
			if err != nil {
				return 0, err
			}
			state = converged
			continue
		}

		middle := state.left + (state.right-state.left)/2
		if hasData(middle) {
			state = boundRange{left: state.left, right: middle - 1, current: middle}
		} else if middle < 0 {
			state = boundRange{left: middle + 1, right: state.right, current: state.current}
		} else {
			state = c.shiftLeftAndSearch(state, middle, visited, hasData)
		}
	}
	return state.current, nil
}

// converge handles the left > right terminal step: it re-probes the best candidate (coercing the
// genesis floor to 1) and, if that fails on a non-trivial chain where nothing was ever confirmed,
// reports failure so the processor keeps the bound in use instead of a bogus 1.
func (c *LowerBoundSearchCalculator) converge(state boundRange, hasData func(int64) bool) (boundRange, error) {
	current := state.current
	if current == 0 {
		current = 1
	}
	if hasData(current) {
		return boundRange{current: current, found: true}, nil
	}
	if current == 1 && state.right > 10 {
		return boundRange{}, fmt.Errorf("upstream '%s' could not detect %s lower bound", c.UpstreamId, c.MainBoundType.String())
	}
	return boundRange{current: current, found: true}, nil
}

// shiftLeftAndSearch ports RecursiveLowerBound.shiftLeftAndSearch: starting just below a no-data
// middle, it scans downward up to maxOffset blocks looking for nearby data. Finding data narrows
// the window left to that block; exhausting the window (or hitting an already-visited block) gives
// up and moves the main search higher. The returned range has found=false so the caller continues.
func (c *LowerBoundSearchCalculator) shiftLeftAndSearch(
	currentData boundRange,
	currentMiddle int64,
	visited map[int64]struct{},
	hasData func(int64) bool,
) boundRange {
	moveRight := boundRange{left: currentMiddle + 1, right: currentData.right, current: currentData.current}
	count := 0
	block := currentMiddle - 1
	for {
		if _, seen := visited[block]; seen || block < 0 {
			return moveRight
		}
		if hasData(block) {
			return boundRange{left: currentData.left, right: block - 1, current: block}
		}
		count++
		if count > c.maxOffset {
			return moveRight
		}
		visited[block] = struct{}{}
		block--
	}
}

func (c *LowerBoundSearchCalculator) withRetryLatestHeight(ctx context.Context, fetchLatestHeight LowerBoundLatestHeightFetcher) (int64, error) {
	executor := failsafe.With(c.createRetryPolicy("")).WithContext(ctx)
	return executor.GetWithExecution(func(exec failsafe.Execution[int64]) (int64, error) {
		return fetchLatestHeight(ctx)
	})
}

func (c *LowerBoundSearchCalculator) withRetryProbe(ctx context.Context, height int64, probe LowerBoundProbe) (bool, error) {
	message := fmt.Sprintf("unable to get data on block %d to calculate lower bounds for upstream '%s'", height, c.UpstreamId)
	retryPolicy := createLowerBoundSearchRetryPolicy[bool](c.retryAttempts, c.retryBaseDelay, c.retryMaxDelay, message, c.allSupportedTypes)
	executor := failsafe.With(retryPolicy).WithContext(ctx)
	return executor.GetWithExecution(func(exec failsafe.Execution[bool]) (bool, error) {
		return probe(ctx, height)
	})
}

func (c *LowerBoundSearchCalculator) createRetryPolicy(onExceedsMessage string) failsafe.Policy[int64] {
	return createLowerBoundSearchRetryPolicy[int64](c.retryAttempts, c.retryBaseDelay, c.retryMaxDelay, onExceedsMessage, c.allSupportedTypes)
}

func createLowerBoundSearchRetryPolicy[T any](
	attempts int,
	baseDelay,
	maxDelay time.Duration,
	onExceedsMessage string,
	types []protocol.LowerBoundType,
) failsafe.Policy[T] {
	if attempts <= 0 {
		attempts = 1
	}
	if baseDelay <= 0 {
		baseDelay = defaultLowerBoundSearchRetryBaseDelay
	}
	if maxDelay < baseDelay {
		maxDelay = baseDelay
	}

	retryPolicy := retrypolicy.NewBuilder[T]()
	retryPolicy.WithMaxAttempts(attempts)
	retryPolicy.WithBackoff(baseDelay, maxDelay)
	retryPolicy.HandleIf(func(result T, err error) bool {
		return err != nil
	})
	retryPolicy.OnRetriesExceeded(func(f failsafe.ExecutionEvent[T]) {
		if f.LastError() != nil && onExceedsMessage != "" {
			stringTypes := lo.Map(types, func(item protocol.LowerBoundType, index int) string {
				return item.String()
			})
			log.Warn().Msgf("%s, bound types %s, cause - %s", onExceedsMessage, strings.Join(stringTypes, ","), f.LastError())
		}
	})
	retryPolicy.ReturnLastFailure()

	return retryPolicy.Build()
}
