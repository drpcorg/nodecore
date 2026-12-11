package lower_bounds_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams/lower_bounds"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fastRetries makes the retry backoff negligible so error-path tests stay quick.
func fastRetries(c *lower_bounds.LowerBoundSearchCalculator) *lower_bounds.LowerBoundSearchCalculator {
	c.SetSearchRetryPolicy(3, time.Millisecond, time.Millisecond)
	return c
}

func plainCalculator() *lower_bounds.LowerBoundSearchCalculator {
	return fastRetries(lower_bounds.NewLowerBoundSearchCalculator("up-1", protocol.BlockBound, time.Minute))
}

func offsetCalculator(maxOffset int) *lower_bounds.LowerBoundSearchCalculator {
	return fastRetries(lower_bounds.NewLowerBoundSearchCalculatorWithOffset(
		"up-1", protocol.BlockBound, []protocol.LowerBoundType{protocol.BlockBound}, time.Minute, maxOffset,
	))
}

func TestLowerBoundSearchBinarySearchesEarliestAvailable(t *testing.T) {
	calculator := plainCalculator()
	calls := make([]int64, 0)

	result, err := calculator.DetectLowerBound(
		context.Background(),
		func(context.Context) (int64, error) { return 8, nil },
		func(_ context.Context, height int64) (bool, error) {
			calls = append(calls, height)
			return height >= 4, nil
		},
	)

	require.NoError(t, err)
	require.Len(t, result, 1)
	assert.Equal(t, protocol.BlockBound, result[0].Type)
	assert.Equal(t, int64(4), result[0].Bound)
	// No block-1 short-circuit: the search runs from the midpoint over [0, 8].
	assert.Equal(t, []int64{4, 1, 2, 3, 4}, calls)
}

// The reported bug: genesis (block 1) is retained but there is a hole above it. The search must
// converge on the real upper boundary, not trust block 1.
func TestLowerBoundSearchIgnoresGenesisWhenHoleFollows(t *testing.T) {
	calculator := plainCalculator()
	calls := make([]int64, 0)

	result, err := calculator.DetectLowerBound(
		context.Background(),
		func(context.Context) (int64, error) { return 10, nil },
		func(_ context.Context, height int64) (bool, error) {
			calls = append(calls, height)
			// data at genesis and from 6 onward, hole in 2..5
			return height == 1 || height >= 6, nil
		},
	)

	require.NoError(t, err)
	require.Len(t, result, 1)
	assert.Equal(t, int64(6), result[0].Bound)
	assert.NotContains(t, calls, int64(1)) // never even needs to probe block 1
}

// A transient error that survives all retries is treated as "no data, search higher" rather than
// aborting the whole detection.
func TestLowerBoundSearchTreatsPersistentErrorAsNoData(t *testing.T) {
	calculator := plainCalculator()

	result, err := calculator.DetectLowerBound(
		context.Background(),
		func(context.Context) (int64, error) { return 8, nil },
		func(_ context.Context, height int64) (bool, error) {
			if height < 4 {
				return false, errors.New("boom")
			}
			return true, nil
		},
	)

	require.NoError(t, err)
	require.Len(t, result, 1)
	assert.Equal(t, int64(4), result[0].Bound)
}

func TestLowerBoundSearchRetriesTransientErrorThenSucceeds(t *testing.T) {
	calculator := plainCalculator()
	attempts := 0

	result, err := calculator.DetectLowerBound(
		context.Background(),
		func(context.Context) (int64, error) { return 1, nil },
		func(_ context.Context, height int64) (bool, error) {
			attempts++
			if attempts == 1 {
				return false, errors.New("temporary")
			}
			return true, nil
		},
	)

	require.NoError(t, err)
	require.Len(t, result, 1)
	assert.Equal(t, int64(1), result[0].Bound)
}

// Convergence guard: on a non-trivial chain where nothing is ever confirmed, detection fails so
// the caller keeps the cached bound instead of a bogus 1.
func TestLowerBoundSearchFailsWhenNothingRetainedOnTallChain(t *testing.T) {
	calculator := plainCalculator()

	result, err := calculator.DetectLowerBound(
		context.Background(),
		func(context.Context) (int64, error) { return 100, nil },
		func(_ context.Context, height int64) (bool, error) { return false, nil },
	)

	require.Error(t, err)
	assert.Nil(t, result)
}

func TestLowerBoundSearchReturnsOneOnTinyChain(t *testing.T) {
	calculator := plainCalculator()

	// latest is small (<=10), so the convergence guard does not fire and block 1 is reported.
	result, err := calculator.DetectLowerBound(
		context.Background(),
		func(context.Context) (int64, error) { return 1, nil },
		func(_ context.Context, height int64) (bool, error) { return true, nil },
	)

	require.NoError(t, err)
	require.Len(t, result, 1)
	assert.Equal(t, int64(1), result[0].Bound)
}

// Plain variant: a previously found bound is confirmed with a single probe (no full re-search).
// Plain variant: the cached bound is only the left edge of the next search, never confirmed and
// returned on its own (see detectPlain). Bounds still only move up.
func TestLowerBoundSearchPlainReSearchesFromCachedBound(t *testing.T) {
	calculator := plainCalculator()
	calls := make([]int64, 0)
	probe := func(_ context.Context, height int64) (bool, error) {
		calls = append(calls, height)
		return height >= 5, nil
	}

	first, err := calculator.DetectLowerBound(context.Background(), func(context.Context) (int64, error) { return 8, nil }, probe)
	require.NoError(t, err)
	assert.Equal(t, int64(5), first[0].Bound)

	callsAfterFirst := len(calls)
	second, err := calculator.DetectLowerBound(context.Background(), func(context.Context) (int64, error) { return 9, nil }, probe)
	require.NoError(t, err)
	assert.Equal(t, int64(5), second[0].Bound)
	// Binary search over [5, 9], not a single confirmation probe of 5.
	assert.Equal(t, []int64{7, 5, 5}, calls[callsAfterFirst:])
}

// coreth-like availability: state for the last 32 blocks plus the trie of every 4096th block,
// persisted forever. Once a search lands on such a block the old cached-confirmation shortcut
// returned it every cycle while the head moved on; the plain search must instead follow the
// window.
func TestLowerBoundSearchPlainDoesNotStickToIsolatedCommitRoot(t *testing.T) {
	const commitInterval, window = 4096, 32
	calculator := plainCalculator()
	latest := int64(2 * commitInterval)
	probe := func(_ context.Context, height int64) (bool, error) {
		return height%commitInterval == 0 || height >= latest-window, nil
	}
	fetchLatest := func(context.Context) (int64, error) { return latest, nil }

	// Cycle 1: the first midpoint of [0, 8192] is exactly the commit root 4096, so the bound lands on it.
	first, err := calculator.DetectLowerBound(context.Background(), fetchLatest, probe)
	require.NoError(t, err)
	require.Equal(t, int64(commitInterval), first[0].Bound)

	// Cycles 2..4: head moves; 4096 still answers, but the bound must follow the window.
	for cycle := 2; cycle <= 4; cycle++ {
		latest += 200
		calls := 0
		counted := func(ctx context.Context, height int64) (bool, error) { calls++; return probe(ctx, height) }
		result, err := calculator.DetectLowerBound(context.Background(), fetchLatest, counted)
		require.NoError(t, err)
		bound := result[0].Bound
		assert.Greater(t, calls, 1, "cycle %d must search, not confirm the cached root", cycle)
		assert.Equal(t, latest-window, bound, "cycle %d: bound must be the start of the live window", cycle)
		assert.NotZero(t, bound%commitInterval, "cycle %d: bound must not be an isolated commit root", cycle)
	}
}

// Offset variant: a previously found bound is confirmed with a single probe.
func TestLowerBoundSearchOffsetReusesCachedBound(t *testing.T) {
	calculator := offsetCalculator(20)
	calls := make([]int64, 0)
	probe := func(_ context.Context, height int64) (bool, error) {
		calls = append(calls, height)
		return height >= 5, nil
	}

	first, err := calculator.DetectLowerBound(context.Background(), func(context.Context) (int64, error) { return 8, nil }, probe)
	require.NoError(t, err)
	assert.Equal(t, int64(5), first[0].Bound)

	callsAfterFirst := len(calls)
	second, err := calculator.DetectLowerBound(context.Background(), func(context.Context) (int64, error) { return 9, nil }, probe)
	require.NoError(t, err)
	assert.Equal(t, int64(5), second[0].Bound)
	// Second run confirms the cached bound with exactly one probe.
	assert.Equal(t, []int64{5}, calls[callsAfterFirst:])
}

// Offset variant: shiftLeftAndSearch tolerates a sporadic missing block below a probed middle.
func TestLowerBoundSearchOffsetToleratesHoleWithinLimit(t *testing.T) {
	calculator := offsetCalculator(20)

	// Data everywhere from 3 up, except a single hole at 6. A plain search probing middle 6
	// would wrongly move higher; the offset scan finds data at 5 just below it.
	result, err := calculator.DetectLowerBound(
		context.Background(),
		func(context.Context) (int64, error) { return 12, nil },
		func(_ context.Context, height int64) (bool, error) {
			if height == 6 {
				return false, nil
			}
			return height >= 3, nil
		},
	)

	require.NoError(t, err)
	require.Len(t, result, 1)
	assert.Equal(t, int64(3), result[0].Bound)
}

// Offset variant: a hole wider than maxOffset is abandoned and the search moves higher.
func TestLowerBoundSearchOffsetAbandonsHoleBeyondLimit(t *testing.T) {
	calculator := offsetCalculator(2)

	// Genuine bound is 9; blocks below it are missing. With maxOffset=2 the downward scan from a
	// no-data middle gives up quickly and the search proceeds upward to the real boundary.
	result, err := calculator.DetectLowerBound(
		context.Background(),
		func(context.Context) (int64, error) { return 12, nil },
		func(_ context.Context, height int64) (bool, error) { return height >= 9, nil },
	)

	require.NoError(t, err)
	require.Len(t, result, 1)
	assert.Equal(t, int64(9), result[0].Bound)
}

// A cancelled context stops the retry loop between attempts instead of exhausting all
// configured attempts: the probe keeps erroring, but once ctx is cancelled the search
// returns promptly rather than retrying up to the (default 30) attempt ceiling.
func TestLowerBoundSearchStopsRetryingOnContextCancellation(t *testing.T) {
	// Use the production retry defaults (30 attempts, 1s base delay): without cancellation
	// this fetch would keep retrying for a long time. With ctx cancelled after the first
	// attempt, failsafe must abort quickly.
	calculator := lower_bounds.NewLowerBoundSearchCalculator("up-1", protocol.BlockBound, time.Minute)

	ctx, cancel := context.WithCancel(context.Background())
	var attempts atomic.Int64

	start := time.Now()
	result, err := calculator.DetectLowerBound(
		ctx,
		func(context.Context) (int64, error) {
			attempts.Add(1)
			cancel() // cancel right after the first attempt
			return 0, errors.New("boom")
		},
		func(_ context.Context, height int64) (bool, error) { return false, nil },
	)

	require.Error(t, err)
	assert.Nil(t, result)
	// The retry loop must not have run anywhere near the 30-attempt ceiling, and it must
	// have returned well before the first 1s backoff would have elapsed had it continued.
	assert.LessOrEqual(t, attempts.Load(), int64(2))
	assert.Less(t, time.Since(start), time.Second)
}

// A bound only moves up while the calculator remembers it. A node that comes back with older
// data is found only after the calculator has forgotten.
func TestLowerBoundSearchCalculatorResetForgetsTheCachedBound(t *testing.T) {
	calculator := plainCalculator()
	earliest := int64(5)
	probe := func(_ context.Context, height int64) (bool, error) { return height >= earliest, nil }
	fetchLatest := func(context.Context) (int64, error) { return 8, nil }

	first, err := calculator.DetectLowerBound(context.Background(), fetchLatest, probe)
	require.NoError(t, err)
	require.Equal(t, int64(5), first[0].Bound)

	earliest = 2
	remembered, err := calculator.DetectLowerBound(context.Background(), fetchLatest, probe)
	require.NoError(t, err)
	require.Equal(t, int64(5), remembered[0].Bound, "the cached bound is the left edge of the search")

	calculator.Reset()

	forgotten, err := calculator.DetectLowerBound(context.Background(), fetchLatest, probe)
	require.NoError(t, err)
	assert.Equal(t, int64(2), forgotten[0].Bound)
}

// A search that is cancelled half-way sees every later probe fail and ends on the last
// block it confirmed, which is too high. That is not a verdict and must not become the left
// edge of the next search.
func TestLowerBoundSearchCancelledSearchIsNotRemembered(t *testing.T) {
	calculator := plainCalculator()
	fetchLatest := func(context.Context) (int64, error) { return 100, nil }
	ctx, cancel := context.WithCancel(context.Background())

	probes := 0
	result, err := calculator.DetectLowerBound(ctx, fetchLatest, func(_ context.Context, height int64) (bool, error) {
		probes++
		if probes == 2 {
			cancel() // the run is stopped after block 50 was confirmed
		}
		return height >= 2, nil
	})
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, result)

	found, err := calculator.DetectLowerBound(context.Background(), fetchLatest, func(_ context.Context, height int64) (bool, error) {
		return height >= 2, nil
	})
	require.NoError(t, err)
	assert.Equal(t, int64(2), found[0].Bound)
}

// data at [100, 1000) and (5000, 10000]: a hole in between
func hasDataAroundHole(height int64) bool {
	return (height >= 100 && height < 1000) || height > 5000
}

// A request failed at 3000, so the bound in use is 3001. Splitting there finds no data at 3000 and
// searches only above it: the start of the range that ends at the head, not the data below the hole.
func TestLowerBoundSearchSplitsAtCurrentBound(t *testing.T) {
	calculator := plainCalculator()
	calculator.SetCurrentBound(3001)
	calls := make([]int64, 0)

	result, err := calculator.DetectLowerBound(
		context.Background(),
		func(context.Context) (int64, error) { return 10000, nil },
		func(_ context.Context, height int64) (bool, error) {
			calls = append(calls, height)
			return hasDataAroundHole(height), nil
		},
	)

	require.NoError(t, err)
	assert.Equal(t, int64(5001), result[0].Bound)
	assert.Equal(t, int64(3000), calls[0], "the first split is at the bound in use")
	for _, height := range calls[1:] {
		assert.Greater(t, height, int64(3000))
	}
}

// The failed block has data again: the split sends the search below the bound in use.
func TestLowerBoundSearchSplitAtCurrentBoundMayGoDown(t *testing.T) {
	calculator := plainCalculator()
	calculator.SetCurrentBound(900)

	result, err := calculator.DetectLowerBound(
		context.Background(),
		func(context.Context) (int64, error) { return 10000, nil },
		func(_ context.Context, height int64) (bool, error) { return height >= 100, nil },
	)

	require.NoError(t, err)
	assert.Equal(t, int64(100), result[0].Bound)
}

// The gallop from the head jumps over a hole narrower than its step; a miss right below the
// bound in use stops it there.
func TestContiguousLowerBoundStopsAtMissBelowCurrentBound(t *testing.T) {
	probe := func(_ context.Context, height int64) (lower_bounds.ContiguousProbeResult, error) {
		if height >= 2000 && height <= 3000 {
			return lower_bounds.ProbeMiss, nil
		}
		return lower_bounds.ProbeHit, nil
	}
	latest := func(context.Context) (int64, error) { return 100000, nil }

	calculator := plainCalculator()
	result, err := calculator.DetectContiguousLowerBound(context.Background(), latest, probe)
	require.NoError(t, err)
	require.Equal(t, int64(1), result[0].Bound, "without a bound in use the gallop misses the hole")

	calculator.SetCurrentBound(2501)
	result, err = calculator.DetectContiguousLowerBound(context.Background(), latest, probe)
	require.NoError(t, err)
	assert.Equal(t, int64(3001), result[0].Bound)
}
