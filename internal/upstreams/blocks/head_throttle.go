package blocks

import (
	"time"

	"github.com/drpcorg/nodecore/internal/config"
	"github.com/drpcorg/nodecore/internal/protocol"
)

// throttledHeadGap is the shortest time between two heads passed on while a head is
// throttled: one head a second, whatever the chain. Once the throttle is on the node is
// known to be over its limit, so nothing needs its heads more often than that; the limit
// itself only decides when the throttle turns on.
const throttledHeadGap = time.Second

// throttleLimits are the numbers one upstream's head throttle works with. They are derived
// once from the chain's expected block time and the resolved head-throttle settings.
type throttleLimits struct {
	// checkPeriod is how often the head's speed is measured.
	checkPeriod time.Duration
	// allowedPerCheck is how many heads the node may deliver in one checkPeriod: speedFactor
	// times the expected number, but never under the configured floor.
	allowedPerCheck float64
	// budgetMax is how many heads above the limit a node may deliver before it is limited.
	budgetMax float64
}

// headAction is what to do with a head the node delivered.
type headAction int

const (
	// passHead: send the head on now.
	passHead headAction = iota
	// keepHead: the head is kept until its gap is over; nothing was kept before it.
	keepHead
	// replaceKeptHead: the head is kept in place of an older kept head, which is dropped.
	replaceKeptHead
)

// headDecision is the outcome of one delivered head.
type headDecision struct {
	action headAction
	// wait is set when the head is kept: how long until it may be released.
	wait time.Duration
	// turnedOn is set for the head the budget could not pay for: the throttle is on from this
	// head. It comes with any action.
	turnedOn bool
}

// throttleCheck is the outcome of one periodic check.
type throttleCheck struct {
	// turnedOff tells that this check turned the throttle off.
	turnedOff bool
	// skipped is how many heads were dropped while the throttle was on; set only with
	// turnedOff.
	skipped uint64
}

// headThrottle decides which heads of one upstream are passed on. It holds no goroutine and
// no clock: its owner feeds it heads, gap-timer firings and periodic checks.
//
// While off it passes everything. In every check period the first allowedPerCheck heads are
// free, and each head after them takes one from the budget. The head that finds the budget
// empty turns the throttle on, in the middle of the period. A check gives the unused part of
// the period's allowance back to the budget, and turns the throttle off when the period was
// within the allowance. While on, one head is passed per throttledHeadGap, always the newest
// one delivered; the heads it replaced are skipped.
//
// So while off, no more than allowedPerCheck plus the budget passes in one period, and a node
// that sends its heads in bursts passes no more than the allowance on average.
//
// What is counted is heads, not heights: a head far ahead of the previous one - a websocket
// back after an outage - is one head, and a repeated block is one more.
//
// A head that is kept leaves only through onGap. Until it does, newer heads take its place
// rather than pass - also right after the throttle turned off - so a kept head is never
// overtaken. The owner calls onGap when the gap is over, and at once when a check reports
// turnedOff.
//
// Not safe for concurrent use.
type headThrottle struct {
	limits throttleLimits

	// on tells whether the head is being limited. onHead turns it on, onCheck turns it off.
	on bool

	// Measuring: how many heads the node delivers.

	// delivered counts the heads the node delivered since the previous check, passed on or
	// not.
	delivered uint64
	// budget is how many heads over the allowance the node may still deliver before it is
	// limited. Each such head takes one from it; a check gives the unused part of the
	// allowance back, up to limits.budgetMax.
	budget float64

	// Pacing: which heads are passed on, decided for every head.

	// lastPassedTime is when a head was last passed on; while on, the next one passes no
	// sooner than throttledHeadGap after it.
	lastPassedTime time.Time
	// keptHead is the one head that arrived too soon and waits for onGap; haveKept tells
	// whether there is one. A newer head replaces it.
	keptHead protocol.Block
	haveKept bool
	// skipped counts the heads replaced while kept, for the log line written when the
	// throttle turns off.
	skipped uint64
}

func newThrottleLimits(expectedBlockTime time.Duration, conf *config.HeadThrottleConfig) throttleLimits {
	var expectedPerSecond float64
	if expectedBlockTime > 0 {
		expectedPerSecond = float64(time.Second) / float64(expectedBlockTime)
	}
	allowedPerSecond := max(conf.SpeedFactor*expectedPerSecond, conf.MinHeadsPerSecond)
	checkSeconds := conf.CheckPeriod.Seconds()

	return throttleLimits{
		checkPeriod:     conf.CheckPeriod,
		allowedPerCheck: allowedPerSecond * checkSeconds,
		budgetMax:       float64(*conf.Budget),
	}
}

func newHeadThrottle(limits throttleLimits) *headThrottle {
	return &headThrottle{
		limits: limits,
		budget: limits.budgetMax,
	}
}

// onHead takes a head the node delivered at now and tells whether it is passed on at once.
// A head that is not passed is kept, replacing any head kept before it.
func (t *headThrottle) onHead(block protocol.Block, now time.Time) headDecision {
	t.delivered++
	turnedOn := t.payForHead()

	if !t.on && !t.haveKept {
		t.lastPassedTime = now
		return headDecision{action: passHead}
	}

	sinceLast := now.Sub(t.lastPassedTime)
	// a kept head is always released first, so a newer head never overtakes it
	if sinceLast >= throttledHeadGap && !t.haveKept {
		t.lastPassedTime = now
		return headDecision{action: passHead, turnedOn: turnedOn}
	}

	action := keepHead
	if t.haveKept {
		action = replaceKeptHead
		t.skipped++
	}
	t.keptHead = block
	t.haveKept = true
	return headDecision{action: action, wait: max(throttledHeadGap-sinceLast, 0), turnedOn: turnedOn}
}

// onGap hands out the kept head, if there is one, as passed on at now.
func (t *headThrottle) onGap(now time.Time) (protocol.Block, bool) {
	if !t.haveKept {
		return protocol.Block{}, false
	}
	t.haveKept = false
	t.lastPassedTime = now
	return t.keptHead, true
}

// onCheck ends a check period: the part of its allowance the node did not use goes back to
// the budget, and a throttle that is on turns off if the period was within the allowance. It
// never turns the throttle on; onHead does.
func (t *headThrottle) onCheck() throttleCheck {
	delivered := float64(t.delivered)
	t.delivered = 0

	var check throttleCheck
	unused := t.limits.allowedPerCheck - delivered
	if unused > 0 {
		t.budget = min(t.budget+unused, t.limits.budgetMax)
	}
	if t.on && unused >= 0 {
		t.on = false
		check.turnedOff = true
		check.skipped = t.skipped
		t.skipped = 0
	}
	return check
}

// payForHead settles the head just counted. The heads within the period's allowance are
// free; one over it takes one from the budget. It reports true when the budget cannot pay,
// which turns the throttle on.
func (t *headThrottle) payForHead() bool {
	if t.on || float64(t.delivered) <= t.limits.allowedPerCheck {
		return false
	}
	if t.budget >= 1 {
		t.budget--
		return false
	}
	t.on = true
	return true
}
