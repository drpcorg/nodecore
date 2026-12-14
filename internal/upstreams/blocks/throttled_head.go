package blocks

import (
	"context"
	"fmt"
	"time"

	"github.com/drpcorg/nodecore/internal/config"
	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/nodecore/pkg/utils"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
)

var headThrottledMetric = prometheus.NewGaugeVec(
	prometheus.GaugeOpts{
		Namespace: config.AppName,
		Subsystem: "upstream",
		Name:      "head_throttled",
		Help:      "Whether the head throttle is limiting the upstream's heads: 1 = throttled, 0 = not",
	},
	[]string{"chain", "upstream"},
)

var headsSkippedMetric = prometheus.NewCounterVec(
	prometheus.CounterOpts{
		Namespace: config.AppName,
		Subsystem: "upstream",
		Name:      "heads_skipped_total",
		Help:      "The number of heads the head throttle skipped",
	},
	[]string{"chain", "upstream"},
)

func init() {
	prometheus.MustRegister(headThrottledMetric, headsSkippedMetric)
}

// ThrottledHead limits how fast a subscription-driven head feeds heads to its reader. A node
// that replays history pushes heads far faster than the chain produces them; past the limit
// only the newest head is passed on, once a second, and the rest are skipped. See
// headThrottle for the rule.
//
// It wraps another Head and is a Head itself: the reader takes heads from HeadsChan exactly
// as it would from the inner head, and everything else is handed to the inner head as is.
// GetCurrentBlock therefore still answers with the newest block the node delivered, skipped
// or not.
type ThrottledHead struct {
	lifecycle  *utils.GenericLifecycle
	upstreamId string
	chain      chains.Chain
	inner      Head
	limits     throttleLimits
	headsChan  chan protocol.Block
}

func NewThrottledHead(
	ctx context.Context,
	upstreamId string,
	chain *chains.ConfiguredChain,
	inner Head,
	conf *config.HeadThrottleConfig,
) *ThrottledHead {
	return &ThrottledHead{
		lifecycle:  utils.NewGenericLifecycle(fmt.Sprintf("%s_throttled_head", upstreamId), ctx),
		upstreamId: upstreamId,
		chain:      chain.Chain,
		inner:      inner,
		limits:     newThrottleLimits(chain.Settings.ExpectedBlockTime, conf),
		headsChan:  make(chan protocol.Block),
	}
}

// Start starts the inner head and the goroutine that passes its heads on. Every run begins
// unthrottled with a full budget. The teardown waits for that goroutine before it stops the
// inner head; the wait is short, because everything the goroutine blocks on also watches the
// run context.
func (t *ThrottledHead) Start() {
	t.lifecycle.Start(func(ctx context.Context) (func(), error) {
		t.inner.Start()

		done := make(chan struct{})
		go func() {
			defer close(done)
			t.run(ctx)
		}()

		return func() {
			<-done
			t.inner.Stop()
		}, nil
	})
}

func (t *ThrottledHead) Stop() {
	t.lifecycle.Stop()
}

func (t *ThrottledHead) Running() bool {
	return t.lifecycle.Running()
}

func (t *ThrottledHead) HeadsChan() chan protocol.Block {
	return t.headsChan
}

func (t *ThrottledHead) OnNoHeadUpdates() {
	t.inner.OnNoHeadUpdates()
}

func (t *ThrottledHead) GetCurrentBlock() protocol.Block {
	return t.inner.GetCurrentBlock()
}

func (t *ThrottledHead) UpdateHead(newHead protocol.Block) {
	t.inner.UpdateHead(newHead)
}

var _ Head = (*ThrottledHead)(nil)

// run passes the inner head's blocks on under a fresh throttle until the run is cancelled.
// A head kept by the throttle lives only here, so it is dropped with the run.
func (t *ThrottledHead) run(ctx context.Context) {
	throttle := newHeadThrottle(t.limits)

	chainName := t.chain.String()
	throttled := headThrottledMetric.WithLabelValues(chainName, t.upstreamId)
	skipped := headsSkippedMetric.WithLabelValues(chainName, t.upstreamId)
	// a run begins unthrottled, and a head that is not running is not being throttled
	throttled.Set(0)
	defer throttled.Set(0)

	checkTicker := time.NewTicker(t.limits.checkPeriod)
	defer checkTicker.Stop()

	// the gap timer runs only while a head is kept
	gapTimer := time.NewTimer(throttledHeadGap)
	gapTimer.Stop()
	defer gapTimer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case block := <-t.inner.HeadsChan():
			decision := throttle.onHead(block, time.Now())
			if decision.turnedOn {
				throttled.Set(1)
				log.Warn().Msgf(
					"upstream %s of %s delivers heads too fast: more than its limit of %.0f in %s, and its budget of %.0f is used up; throttling them",
					t.upstreamId, t.chain, t.limits.allowedPerCheck, t.limits.checkPeriod, t.limits.budgetMax,
				)
			}
			switch decision.action {
			case passHead:
				if !t.pass(ctx, block) {
					return
				}
				continue
			case replaceKeptHead:
				skipped.Inc()
			case keepHead:
			}
			// the kept head goes out when the gap since the last passed head is over; wait is
			// always the time left until then, so setting the timer again for a head that
			// replaced the kept one does not move that moment
			gapTimer.Reset(decision.wait)
		case <-gapTimer.C:
			if block, ok := throttle.onGap(time.Now()); ok {
				if !t.pass(ctx, block) {
					return
				}
			}
		case <-checkTicker.C:
			check := throttle.onCheck()
			if !check.turnedOff {
				continue
			}
			throttled.Set(0)
			log.Warn().Msgf(
				"upstream %s of %s is back to a normal head rate, %d heads were skipped",
				t.upstreamId, t.chain, check.skipped,
			)
			// the throttle is off: the head it still keeps goes out now, not at the end of its gap
			if block, ok := throttle.onGap(time.Now()); ok {
				gapTimer.Stop()
				if !t.pass(ctx, block) {
					return
				}
			}
		}
	}
}

// pass hands a block to the reader. It reports false when the run ended first: nobody reads
// the channel once the head is stopped, and a send parked here would deliver this block on
// the next start as if it were fresh.
func (t *ThrottledHead) pass(ctx context.Context, block protocol.Block) bool {
	select {
	case t.headsChan <- block:
		return true
	case <-ctx.Done():
		return false
	}
}
