package blocks

import (
	"testing"
	"time"

	"github.com/drpcorg/nodecore/internal/config"
	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var throttleTestBase = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// resolvedThrottle is an enabled head throttle with the default numbers, the way config
// resolves it onto an upstream.
func resolvedThrottle() *config.HeadThrottleConfig {
	return &config.HeadThrottleConfig{
		Enabled:           new(true),
		SpeedFactor:       10,
		MinHeadsPerSecond: 10,
		Budget:            new(int64(2000)),
		CheckPeriod:       10 * time.Second,
	}
}

func atMs(ms int) time.Time {
	return throttleTestBase.Add(time.Duration(ms) * time.Millisecond)
}

func heightBlock(height uint64) protocol.Block {
	return protocol.NewBlockWithHeights(height, 0)
}

// deliverHeads feeds count heads to the throttle, all at the same moment.
func deliverHeads(th *headThrottle, count, ms int) {
	for i := range count {
		th.onHead(heightBlock(uint64(i)), atMs(ms))
	}
}

func ethereumThrottle() *headThrottle {
	return newHeadThrottle(newThrottleLimits(12*time.Second, resolvedThrottle()))
}

// passedOf feeds count heads to the throttle, all at the same moment, and returns how many of
// them it passed on at once.
func passedOf(th *headThrottle, count, ms int) int {
	passed := 0
	for i := range count {
		if th.onHead(heightBlock(uint64(i)), atMs(ms)).action == passHead {
			passed++
		}
	}
	return passed
}

// onThrottle is an Ethereum throttle driven into ON mode an hour before the test's clock
// starts, with nothing kept, so the first head of the test finds the gap long over.
func onThrottle(t *testing.T) *headThrottle {
	t.Helper()
	th := ethereumThrottle()
	deliverHeads(th, 2101, -3_600_000) // 100 are free, 2000 empty the budget, one more turns it on
	require.True(t, th.on)
	_, kept := th.onGap(atMs(-3_599_000))
	require.True(t, kept)
	require.False(t, th.onCheck().turnedOff) // a period over the allowance: stays on
	return th
}

func TestNewThrottleLimits(t *testing.T) {
	tests := []struct {
		name            string
		blockTime       time.Duration
		allowedPerCheck float64
	}{
		{"bitcoin", 10 * time.Minute, 100},
		{"taiko", 150 * time.Second, 100},
		{"ethereum", 12 * time.Second, 100},
		{"lisk", 2 * time.Second, 100},
		{"one second is still on the floor", time.Second, 100},
		{"bsc", 750 * time.Millisecond, 133.33},
		{"arbitrum nova", 260 * time.Millisecond, 384.62},
		{"base", 200 * time.Millisecond, 500},
		{"aptos", 100 * time.Millisecond, 1000},
		{"unknown block time", 0, 100},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			limits := newThrottleLimits(tt.blockTime, resolvedThrottle())

			assert.InDelta(t, tt.allowedPerCheck, limits.allowedPerCheck, 0.01)
			assert.Equal(t, 2000.0, limits.budgetMax)
			assert.Equal(t, 10*time.Second, limits.checkPeriod)
		})
	}
}

func TestNewThrottleLimitsUsesTheConfiguredNumbers(t *testing.T) {
	conf := &config.HeadThrottleConfig{
		Enabled:           new(true),
		SpeedFactor:       20,
		MinHeadsPerSecond: 4,
		Budget:            new(int64(50)),
		CheckPeriod:       5 * time.Second,
	}

	slow := newThrottleLimits(12*time.Second, conf) // 20 × 1/12 is under the floor of 4
	assert.InDelta(t, 20, slow.allowedPerCheck, 0.001)
	assert.Equal(t, 50.0, slow.budgetMax)
	assert.Equal(t, 5*time.Second, slow.checkPeriod)

	fast := newThrottleLimits(time.Second, conf) // 20 × 1 is over the floor
	assert.InDelta(t, 100, fast.allowedPerCheck, 0.001)
}

func TestThrottledHeadGapIsOneSecond(t *testing.T) {
	assert.Equal(t, time.Second, throttledHeadGap)
}

func TestHeadThrottlePassesEverythingWhileOff(t *testing.T) {
	th := ethereumThrottle()
	for i := range 300 {
		assert.Equal(t, headDecision{action: passHead}, th.onHead(heightBlock(uint64(1000+i)), atMs(i)))
	}
	assert.Equal(t, uint64(300), th.delivered)
	assert.Equal(t, 1800.0, th.budget) // 100 were free, 200 came from the budget

	check := th.onCheck()
	assert.False(t, check.turnedOff)
	assert.False(t, th.on)
	assert.Equal(t, 1800.0, th.budget) // a period over the allowance refills nothing
}

func TestHeadThrottleChargesOnlyHeadsOverTheAllowance(t *testing.T) {
	th := ethereumThrottle()
	deliverHeads(th, 100, 0)
	assert.Equal(t, 2000.0, th.budget)

	th.onHead(heightBlock(100), atMs(1))
	assert.Equal(t, 1999.0, th.budget)

	// the allowance is per period: after a check the first 100 heads are free again
	th.onCheck()
	deliverHeads(th, 100, 10_000)
	assert.Equal(t, 1999.0, th.budget)
}

func TestHeadThrottleChargesFromTheFirstHeadOverAFractionalAllowance(t *testing.T) {
	th := newHeadThrottle(newThrottleLimits(750*time.Millisecond, resolvedThrottle())) // BSC: 133.33 a period
	deliverHeads(th, 133, 0)
	assert.Equal(t, 2000.0, th.budget)

	th.onHead(heightBlock(133), atMs(1))
	assert.Equal(t, 1999.0, th.budget)
}

func TestHeadThrottleBudgetRefillsAndIsCapped(t *testing.T) {
	th := ethereumThrottle()
	deliverHeads(th, 300, 0)
	th.onCheck()
	require.Equal(t, 1800.0, th.budget)

	for i, expected := range []float64{1899, 1998, 2000, 2000} {
		th.onHead(heightBlock(uint64(1300+i)), atMs(10_000*(i+1)))
		check := th.onCheck()
		assert.False(t, check.turnedOff)
		assert.Equal(t, expected, th.budget)
	}
}

func TestHeadThrottleTurnsOnAtTheHeadTheBudgetCannotPayFor(t *testing.T) {
	th := ethereumThrottle()
	for i := range 2100 {
		require.Equal(t, headDecision{action: passHead}, th.onHead(heightBlock(uint64(i)), atMs(0)))
	}
	assert.Equal(t, 0.0, th.budget)
	assert.False(t, th.on)

	// head 2101: 100 were free, 2000 came from the budget, nothing is left for this one
	assert.Equal(t, headDecision{action: keepHead, wait: time.Second, turnedOn: true}, th.onHead(heightBlock(2100), atMs(0)))
	assert.True(t, th.on)
	// it is on already: the next head does not turn it on again
	assert.Equal(t, headDecision{action: replaceKeptHead, wait: time.Second}, th.onHead(heightBlock(2101), atMs(0)))

	deliverHeads(th, 2898, 0)
	check := th.onCheck()
	assert.False(t, check.turnedOff)
	assert.True(t, th.on)

	// still too fast: stays on
	deliverHeads(th, 5000, 10_000)
	assert.False(t, th.onCheck().turnedOff)
	assert.True(t, th.on)
}

func TestHeadThrottleTheHeadThatTurnsItOnPassesWhenTheGapIsOver(t *testing.T) {
	conf := resolvedThrottle()
	conf.Budget = new(int64(0))
	th := newHeadThrottle(newThrottleLimits(12*time.Second, conf))
	deliverHeads(th, 100, 0)

	// over the allowance with no budget, but five seconds after the last passed head
	assert.Equal(t, headDecision{action: passHead, turnedOn: true}, th.onHead(heightBlock(100), atMs(5000)))
	assert.True(t, th.on)
}

func TestHeadThrottleBurstsWithQuietPeriodsPassOnlyTheLimit(t *testing.T) {
	// a node that sends its heads in bursts and is silent in between: 1024 heads every 40 s
	th := ethereumThrottle()
	quietChecks := func() {
		t.Helper()
		for range 3 {
			th.onCheck()
		}
	}

	assert.Equal(t, 1024, passedOf(th, 1024, 0))
	th.onCheck()
	quietChecks()
	require.Equal(t, 1376.0, th.budget) // 2000 − 924 + 300

	assert.Equal(t, 1024, passedOf(th, 1024, 40_000))
	th.onCheck()
	quietChecks()
	require.Equal(t, 752.0, th.budget)

	// the third burst empties the budget part-way: 100 free heads and 752 paid ones pass
	assert.Equal(t, 852, passedOf(th, 1024, 80_000))
	assert.True(t, th.on)
	_, kept := th.onGap(atMs(81_000))
	require.True(t, kept)
	assert.False(t, th.onCheck().turnedOff)

	// the silence turns it off, but only 300 heads of budget are back before the next burst
	assert.True(t, th.onCheck().turnedOff)
	th.onCheck()
	th.onCheck()
	require.Equal(t, 300.0, th.budget)

	assert.Equal(t, 400, passedOf(th, 1024, 120_000))
	assert.True(t, th.on)
}

func TestHeadThrottleSlowCatchUpTurnsOnInTheSeventeenthPeriod(t *testing.T) {
	th := newHeadThrottle(newThrottleLimits(2*time.Second, resolvedThrottle())) // Lisk

	for n := 1; n <= 16; n++ {
		assert.Equal(t, 220, passedOf(th, 220, 10_000*n), "period %d", n)
		assert.False(t, th.onCheck().turnedOff, "period %d", n)
		assert.Equal(t, 2000.0-120.0*float64(n), th.budget, "period %d", n)
	}

	// 80 heads of budget are left: 100 free and 80 paid heads pass, the next one turns it on
	assert.Equal(t, 180, passedOf(th, 180, 170_000))
	assert.False(t, th.on)
	assert.True(t, th.onHead(heightBlock(180), atMs(170_000)).turnedOn)
}

func TestHeadThrottleAHeightJumpIsOneHead(t *testing.T) {
	// a websocket that comes back after an outage delivers a head far ahead of the last one;
	// that is one head, not a flood
	th := ethereumThrottle()
	th.onHead(heightBlock(21_000_000), atMs(0))
	th.onHead(heightBlock(21_900_000), atMs(1))

	assert.Equal(t, uint64(2), th.delivered)
	assert.Equal(t, 2000.0, th.budget)
	assert.False(t, th.on)
}

func TestHeadThrottleCountsEveryDeliveredHead(t *testing.T) {
	// the same block again and a block that went back are heads the node delivered too
	th := ethereumThrottle()
	th.onHead(heightBlock(1000), atMs(0))
	th.onHead(heightBlock(1000), atMs(1))
	th.onHead(heightBlock(990), atMs(2))
	assert.Equal(t, uint64(3), th.delivered)

	// the count starts over after a check
	th.onCheck()
	assert.Equal(t, uint64(0), th.delivered)
}

func TestHeadThrottleCheckWithoutAHead(t *testing.T) {
	th := ethereumThrottle()

	assert.Equal(t, throttleCheck{}, th.onCheck())
	assert.Equal(t, 2000.0, th.budget)
	assert.False(t, th.on)
}

func TestHeadThrottleOnModePassesOneHeadPerSecond(t *testing.T) {
	th := onThrottle(t)

	assert.Equal(t, headDecision{action: passHead}, th.onHead(heightBlock(1), atMs(0)))
	assert.Equal(t, headDecision{action: keepHead, wait: 550 * time.Millisecond}, th.onHead(heightBlock(2), atMs(450)))
	assert.Equal(t, headDecision{action: replaceKeptHead, wait: 100 * time.Millisecond}, th.onHead(heightBlock(3), atMs(900)))

	block, ok := th.onGap(atMs(1000))
	assert.True(t, ok)
	assert.Equal(t, uint64(3), block.Height)

	assert.Equal(t, headDecision{action: keepHead, wait: 650 * time.Millisecond}, th.onHead(heightBlock(4), atMs(1350)))
}

func TestHeadThrottleOnGapWithNothingKept(t *testing.T) {
	th := onThrottle(t)

	_, ok := th.onGap(atMs(0))
	assert.False(t, ok)
}

func TestHeadThrottleOnModeNeverDelaysAHeadPastTheGap(t *testing.T) {
	th := onThrottle(t)

	for i := range 5 {
		// one head per 12 s: slower than one a second, so each passes at once
		assert.Equal(t, headDecision{action: passHead}, th.onHead(heightBlock(uint64(i)), atMs(i*12_000)))
	}
}

func TestHeadThrottleKeptHeadIsNeverOvertaken(t *testing.T) {
	th := onThrottle(t)
	require.Equal(t, passHead, th.onHead(heightBlock(1), atMs(0)).action)
	require.Equal(t, headDecision{action: keepHead, wait: 550 * time.Millisecond}, th.onHead(heightBlock(2), atMs(450)))

	// the gap is over but the timer has not released head 2 yet: head 3 must not jump the queue
	assert.Equal(t, headDecision{action: replaceKeptHead}, th.onHead(heightBlock(3), atMs(1500)))

	block, ok := th.onGap(atMs(1500))
	assert.True(t, ok)
	assert.Equal(t, uint64(3), block.Height)
}

func TestHeadThrottleTurnsOffAndHandsOutTheKeptHead(t *testing.T) {
	th := onThrottle(t)
	require.Equal(t, passHead, th.onHead(heightBlock(4), atMs(0)).action)
	th.onHead(heightBlock(5), atMs(10))
	th.onHead(heightBlock(6), atMs(20))
	th.onHead(heightBlock(7), atMs(30))

	check := th.onCheck() // four heads since the last check: within the allowance
	assert.True(t, check.turnedOff)
	assert.Equal(t, uint64(2), check.skipped)
	assert.False(t, th.on)
	assert.Equal(t, 96.0, th.budget) // the unused part of the allowance is back

	// the kept head is handed out by onGap, once
	block, ok := th.onGap(atMs(40))
	assert.True(t, ok)
	assert.Equal(t, uint64(7), block.Height)
	_, ok = th.onGap(atMs(100))
	assert.False(t, ok)

	// the counter starts over
	th.onHead(heightBlock(8), atMs(10_000))
	next := th.onCheck()
	assert.False(t, next.turnedOff)
	assert.Equal(t, uint64(0), next.skipped)
}

func TestHeadThrottleKeptHeadIsNotOvertakenAfterTurningOff(t *testing.T) {
	th := onThrottle(t)
	require.Equal(t, passHead, th.onHead(heightBlock(4), atMs(0)).action)
	require.Equal(t, keepHead, th.onHead(heightBlock(5), atMs(10)).action)
	require.True(t, th.onCheck().turnedOff)

	// head 5 is still kept: a newer head must not come out before it, even though the
	// throttle is off now - it takes the kept head's place instead
	assert.Equal(t, headDecision{action: replaceKeptHead, wait: 980 * time.Millisecond}, th.onHead(heightBlock(6), atMs(20)))

	block, ok := th.onGap(atMs(1000))
	assert.True(t, ok)
	assert.Equal(t, uint64(6), block.Height)

	// with nothing kept the throttle is plainly off again
	assert.Equal(t, headDecision{action: passHead}, th.onHead(heightBlock(7), atMs(1001)))
	assert.Equal(t, headDecision{action: passHead}, th.onHead(heightBlock(8), atMs(1002)))
}

func TestHeadThrottleTurnsOffWithNothingKept(t *testing.T) {
	th := onThrottle(t)

	check := th.onCheck()
	assert.True(t, check.turnedOff)
	assert.Equal(t, uint64(0), check.skipped)

	_, ok := th.onGap(atMs(0))
	assert.False(t, ok)
}

func TestHeadThrottleStaysOffAtACheckOverTheAllowance(t *testing.T) {
	// the check never turns the throttle on: that is decided head by head
	th := ethereumThrottle()
	deliverHeads(th, 2100, 0)

	assert.Equal(t, throttleCheck{}, th.onCheck())
	assert.False(t, th.on)
}

func TestHeadThrottleZeroBudgetTurnsOnAtTheFirstHeadOverTheAllowance(t *testing.T) {
	conf := resolvedThrottle()
	conf.Budget = new(int64(0))
	th := newHeadThrottle(newThrottleLimits(12*time.Second, conf))

	assert.Equal(t, 100, passedOf(th, 100, 0)) // exactly the allowance is not over it
	assert.False(t, th.on)

	assert.True(t, th.onHead(heightBlock(100), atMs(0)).turnedOn)
}
