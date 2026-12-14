package blocks

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/nodecore/pkg/utils"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// scriptedHead is an inner head a test drives by hand: it delivers what the test sends to
// heads and records what the wrapper asks of it.
type scriptedHead struct {
	heads   chan protocol.Block
	starts  atomic.Int32
	stops   atomic.Int32
	nudges  atomic.Int32
	current *utils.Atomic[protocol.Block]
}

func newScriptedHead() *scriptedHead {
	return &scriptedHead{
		heads:   make(chan protocol.Block),
		current: utils.NewAtomic[protocol.Block](),
	}
}

func (s *scriptedHead) Start() { s.starts.Add(1) }

func (s *scriptedHead) Stop() { s.stops.Add(1) }

func (s *scriptedHead) Running() bool { return s.starts.Load() > s.stops.Load() }

func (s *scriptedHead) HeadsChan() chan protocol.Block { return s.heads }

func (s *scriptedHead) OnNoHeadUpdates() { s.nudges.Add(1) }

func (s *scriptedHead) GetCurrentBlock() protocol.Block { return s.current.Load() }

func (s *scriptedHead) UpdateHead(block protocol.Block) { s.current.Store(block) }

// headRecorder reads everything a head passes on, with the time it came out.
type headRecorder struct {
	mu      sync.Mutex
	heights []uint64
	times   []time.Time
}

func recordHeads(ctx context.Context, heads <-chan protocol.Block) *headRecorder {
	recorder := &headRecorder{}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case block := <-heads:
				recorder.mu.Lock()
				recorder.heights = append(recorder.heights, block.Height)
				recorder.times = append(recorder.times, time.Now())
				recorder.mu.Unlock()
			}
		}
	}()
	return recorder
}

func (r *headRecorder) all() []uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.heights)
}

func (r *headRecorder) last() uint64 {
	heights := r.all()
	if len(heights) == 0 {
		return 0
	}
	return heights[len(heights)-1]
}

// seenAt is when the head of the given height came out.
func (r *headRecorder) seenAt(height uint64) (time.Time, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if i := slices.Index(r.heights, height); i >= 0 {
		return r.times[i], true
	}
	return time.Time{}, false
}

// countBetween is how many heads came out in [from, to).
func (r *headRecorder) countBetween(from, to time.Time) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	count := 0
	for _, seen := range r.times {
		if !seen.Before(from) && seen.Before(to) {
			count++
		}
	}
	return count
}

// flood delivers perSecond heights a second for the given time, starting at from, and
// returns the last height it delivered.
func flood(ctx context.Context, heads chan<- protocol.Block, from uint64, perSecond int, duration time.Duration) uint64 {
	interval := time.Second / time.Duration(perSecond)
	total := int(duration / interval)
	height := from
	for i := range total {
		height = from + uint64(i)
		select {
		case heads <- protocol.NewBlockWithHeights(height, 0):
		case <-ctx.Done():
			return height
		}
		time.Sleep(interval)
	}
	return height
}

func deliver(t *testing.T, heads chan<- protocol.Block, height uint64) {
	t.Helper()
	select {
	case heads <- protocol.NewBlockWithHeights(height, 0):
	case <-time.After(time.Minute):
		require.FailNow(t, "the throttled head did not take a head from its inner head")
	}
}

// gatheredValue reads a gauge or counter of one upstream from the default registry, the way
// a scrape sees it. A series that was never written reads as zero.
func gatheredValue(t *testing.T, name, upstreamId string) float64 {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	require.NoError(t, err)
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetName() == "upstream" && label.GetValue() == upstreamId {
					return metric.GetGauge().GetValue() + metric.GetCounter().GetValue()
				}
			}
		}
	}
	return 0
}

func ethereumThrottledHead(ctx context.Context, inner Head) *ThrottledHead {
	return NewThrottledHead(ctx, "up", chains.GetChain(chains.ETHEREUM.String()), inner, resolvedThrottle())
}

func TestThrottledHeadPassesHeadsThroughWhileOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		inner := newScriptedHead()
		throttled := ethereumThrottledHead(ctx, inner)
		throttled.Start()
		defer throttled.Stop()
		recorder := recordHeads(ctx, throttled.HeadsChan())

		for i := range 5 {
			deliver(t, inner.heads, uint64(100+i))
			synctest.Wait()
			assert.Equal(t, uint64(100+i), recorder.last(), "a head must come out at once")
			time.Sleep(12 * time.Second)
		}

		assert.Equal(t, []uint64{100, 101, 102, 103, 104}, recorder.all())
	})
}

func TestThrottledHeadLimitsAFlood(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		inner := newScriptedHead()
		throttled := ethereumThrottledHead(ctx, inner)
		throttled.Start()
		defer throttled.Stop()
		recorder := recordHeads(ctx, throttled.HeadsChan())
		start := time.Now()

		flood(ctx, inner.heads, 1000, 500, 30*time.Second)
		synctest.Wait()

		// 100 heads are free and 2000 come from the budget: 2100 pass in the first 4.2 s
		assert.Equal(t, 2100, recorder.countBetween(start, start.Add(4200*time.Millisecond)))
		// from then on: one head a second, well before the first check
		assert.InDelta(t, 5, recorder.countBetween(start.Add(4200*time.Millisecond), start.Add(10*time.Second)), 1)
		assert.InDelta(t, 10, recorder.countBetween(start.Add(10*time.Second), start.Add(20*time.Second)), 1)
		assert.InDelta(t, 10, recorder.countBetween(start.Add(20*time.Second), start.Add(30*time.Second)), 1)
		assert.True(t, slices.IsSorted(recorder.all()), "heads must come out in the order they were delivered")
	})
}

func TestThrottledHeadLimitsBurstsWithQuietGaps(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		inner := newScriptedHead()
		throttled := ethereumThrottledHead(ctx, inner)
		throttled.Start()
		defer throttled.Stop()
		recorder := recordHeads(ctx, throttled.HeadsChan())
		start := time.Now()

		// 1000 heads in two seconds, then 38 s of silence, five times over. Each burst starts
		// 5 s into a check period.
		passedOfBurst := make([]int, 0, 5)
		var last uint64
		for burst := range 5 {
			began := start.Add(time.Duration(burst)*40*time.Second + 5*time.Second)
			time.Sleep(time.Until(began))
			last = flood(ctx, inner.heads, uint64(1_000_000*(burst+1)), 500, 2*time.Second)
			time.Sleep(3 * time.Second)
			synctest.Wait()
			passedOfBurst = append(passedOfBurst, recorder.countBetween(began, began.Add(5*time.Second)))
		}

		// the budget covers the first two bursts: 2000 → 1100 → 1400 after three quiet checks → 500 → 800
		assert.Equal(t, 1000, passedOfBurst[0])
		assert.Equal(t, 1000, passedOfBurst[1])
		// the third empties it part-way: 100 free heads and 800 paid ones, then one a second
		assert.InDelta(t, 901, passedOfBurst[2], 2)
		// only 300 heads of budget come back in the silence: 100 free and 300 paid heads of
		// each later burst pass, which is the limit of 10 a second over the 40 s
		assert.InDelta(t, 402, passedOfBurst[3], 2)
		assert.InDelta(t, 402, passedOfBurst[4], 2)
		assert.Equal(t, last, recorder.last(), "the newest head of a burst must still come out")
	})
}

func TestThrottledHeadDoesNotThrottleAfterAHeightJump(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		inner := newScriptedHead()
		throttled := NewThrottledHead(ctx, "up", chains.GetChain("base"), inner, resolvedThrottle())
		throttled.Start()
		defer throttled.Stop()
		recorder := recordHeads(ctx, throttled.HeadsChan())

		// the websocket was away for half an hour: the next head is 9000 blocks ahead
		deliver(t, inner.heads, 1_000_000)
		deliver(t, inner.heads, 1_009_000)
		// and the node goes on at its normal five blocks a second through three checks
		last := flood(ctx, inner.heads, 1_009_001, 5, 30*time.Second)
		synctest.Wait()

		passed := recorder.all()
		assert.Len(t, passed, 2+150, "a healthy node must lose no head after a jump")
		assert.Equal(t, last, passed[len(passed)-1])
	})
}

func TestThrottledHeadReleasesTheNewestHeadWhenTheFloodStops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		inner := newScriptedHead()
		throttled := ethereumThrottledHead(ctx, inner)
		throttled.Start()
		defer throttled.Stop()
		recorder := recordHeads(ctx, throttled.HeadsChan())

		lastDelivered := flood(ctx, inner.heads, 1000, 500, 25*time.Second)
		time.Sleep(throttledHeadGap)
		synctest.Wait()

		assert.Equal(t, lastDelivered, recorder.last())
	})
}

func TestThrottledHeadTurnsOffAfterTheNodeSlowsDown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		inner := newScriptedHead()
		throttled := ethereumThrottledHead(ctx, inner)
		throttled.Start()
		defer throttled.Stop()
		recorder := recordHeads(ctx, throttled.HeadsChan())

		height := flood(ctx, inner.heads, 1000, 500, 20*time.Second)
		// the check 10 s after the flood sees the head standing still and turns the throttle off
		time.Sleep(12 * time.Second)

		// two heads right after each other: a throttled head would keep the second one
		deliver(t, inner.heads, height+1)
		deliver(t, inner.heads, height+2)
		synctest.Wait()

		passed := recorder.all()
		assert.Equal(t, []uint64{height + 1, height + 2}, passed[len(passed)-2:])
	})
}

func TestThrottledHeadHandsOutTheKeptHeadWhenItTurnsOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		inner := newScriptedHead()
		throttled := ethereumThrottledHead(ctx, inner)
		throttled.Start()
		defer throttled.Stop()
		recorder := recordHeads(ctx, throttled.HeadsChan())
		start := time.Now()

		// throttled 4.2 s in, when the budget is empty; the check at 20 s still sees the last
		// second of the flood and keeps it on
		height := flood(ctx, inner.heads, 1000, 500, 11*time.Second)
		time.Sleep(time.Until(start.Add(29_990 * time.Millisecond)))

		// 10 ms before the check at 30 s: the first head passes, the second is kept for a
		// whole gap, until 30.990 s
		deliver(t, inner.heads, height+1)
		deliver(t, inner.heads, height+2)
		time.Sleep(11 * time.Millisecond)
		// the check at 30 s found the head within the limit and turned the throttle off
		deliver(t, inner.heads, height+3)
		synctest.Wait()

		seen, ok := recorder.seenAt(height + 2)
		require.True(t, ok)
		assert.Equal(t, start.Add(30*time.Second), seen, "the kept head must go out when the throttle turns off, not at the end of its gap")
		passed := recorder.all()
		assert.Equal(t, []uint64{height + 1, height + 2, height + 3}, passed[len(passed)-3:])
	})
}

func TestThrottledHeadDelegatesToTheInnerHead(t *testing.T) {
	inner := newScriptedHead()
	throttled := ethereumThrottledHead(t.Context(), inner)
	assert.False(t, throttled.Running())

	throttled.Start()
	assert.True(t, throttled.Running())
	assert.Equal(t, int32(1), inner.starts.Load())

	throttled.OnNoHeadUpdates()
	assert.Equal(t, int32(1), inner.nudges.Load())

	throttled.UpdateHead(protocol.NewBlockWithHeights(77, 0))
	assert.Equal(t, uint64(77), inner.GetCurrentBlock().Height)
	assert.Equal(t, uint64(77), throttled.GetCurrentBlock().Height)

	throttled.Stop()
	assert.False(t, throttled.Running())
	assert.Equal(t, int32(1), inner.stops.Load())
}

func TestThrottledHeadStopReturnsWithASendParked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		inner := newScriptedHead()
		throttled := ethereumThrottledHead(t.Context(), inner)
		throttled.Start()

		// nobody reads HeadsChan: the head is taken from the inner head and its send parks
		deliver(t, inner.heads, 100)
		synctest.Wait()

		throttled.Stop() // a Stop that hangs here deadlocks the bubble and fails the test
		assert.Equal(t, int32(1), inner.stops.Load())
	})
}

func TestThrottledHeadTakesNoMoreHeadsWhileTheConsumerIsBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		inner := newScriptedHead()
		throttled := ethereumThrottledHead(ctx, inner)
		throttled.Start()
		defer throttled.Stop()

		var delivered atomic.Int32
		go func() {
			for height := uint64(1); height <= 100; height++ {
				select {
				case inner.heads <- protocol.NewBlockWithHeights(height, 0):
					delivered.Add(1)
				case <-ctx.Done():
					return
				}
			}
		}()

		// the consumer does not read: one head is held in the parked send, the rest stay
		// with the inner head
		time.Sleep(5 * time.Second)
		synctest.Wait()
		assert.Equal(t, int32(1), delivered.Load())

		assert.Equal(t, uint64(1), (<-throttled.HeadsChan()).Height)
		synctest.Wait()
		assert.Equal(t, int32(2), delivered.Load())
	})
}

func TestThrottledHeadRestartDropsTheKeptHead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		inner := newScriptedHead()
		throttled := ethereumThrottledHead(ctx, inner)
		throttled.Start()
		defer throttled.Stop()
		recorder := recordHeads(ctx, throttled.HeadsChan())

		flood(ctx, inner.heads, 1000, 500, 15*time.Second) // throttled since the budget ran out, 4.2 s in
		// two heads with no time between them: the second one cannot pass and is kept
		deliver(t, inner.heads, 900_000)
		deliver(t, inner.heads, 900_001)
		synctest.Wait()

		throttled.Stop()
		before := len(recorder.all())
		throttled.Start()

		// a fresh run is off with a full budget: 300 heads at once all pass
		expected := make([]uint64, 0, 300)
		for i := range 300 {
			deliver(t, inner.heads, uint64(5+i))
			expected = append(expected, uint64(5+i))
		}
		time.Sleep(time.Second)
		synctest.Wait()

		assert.Equal(t, expected, recorder.all()[before:])
		assert.NotContains(t, recorder.all(), uint64(900_001), "the head kept by the stopped run must never come out")
	})
}

func TestThrottledHeadExportsItsState(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		inner := newScriptedHead()
		throttled := NewThrottledHead(ctx, "metrics-up", chains.GetChain(chains.ETHEREUM.String()), inner, resolvedThrottle())
		throttled.Start()
		recordHeads(ctx, throttled.HeadsChan())
		throttledNow := func() float64 { return gatheredValue(t, "nodecore_upstream_head_throttled", "metrics-up") }
		skippedTotal := func() float64 { return gatheredValue(t, "nodecore_upstream_heads_skipped_total", "metrics-up") }
		skippedBefore := skippedTotal()

		// the budget is empty 4.2 s in: the throttle is reported on before any check
		height := flood(ctx, inner.heads, 1000, 500, 5*time.Second)
		synctest.Wait()
		assert.Equal(t, 1.0, throttledNow())

		height = flood(ctx, inner.heads, height+1, 500, 15*time.Second)
		time.Sleep(time.Millisecond) // past the check at 20 s
		synctest.Wait()

		assert.Equal(t, 1.0, throttledNow())
		// 7900 heads were delivered since it turned on: 15 passed, one is kept, the rest skipped
		assert.InDelta(t, 7884, skippedTotal()-skippedBefore, 5)

		// the node slows down: the check at 30 s turns the throttle off
		time.Sleep(11 * time.Second)
		deliver(t, inner.heads, height+1)
		synctest.Wait()
		assert.Equal(t, 0.0, throttledNow())

		// a stopped head is not reported as throttled
		flood(ctx, inner.heads, 2_000_000, 500, 25*time.Second)
		synctest.Wait()
		require.Equal(t, 1.0, throttledNow())
		throttled.Stop()
		assert.Equal(t, 0.0, throttledNow())
	})
}
