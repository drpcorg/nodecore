package lower_bounds

import (
	"context"
	"fmt"
	"time"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/pkg/utils"
	"github.com/rs/zerolog/log"
	"github.com/samber/lo"
)

type LowerBoundProcessor interface {
	utils.Lifecycle
	Subscribe(name string) *utils.Subscription[protocol.LowerBoundData]
	PredictLowerBound(boundType protocol.LowerBoundType, timeOffset int64) int64
}

// headBoundsInterval is how often head-relative bounds are recomputed from the head.
const headBoundsInterval = 10 * time.Second

// ManualBound is a configured bound: Value itself, or head + Value (Value < 0) when Head is set.
type ManualBound struct {
	Value int64
	Head  bool
}

// HeadSource is the upstream's head; a zero height means it is not known yet.
type HeadSource interface {
	GetCurrentBlock() protocol.Block
}

type GenericLowerBoundProcessor struct {
	upstreamId   string
	initialDelay time.Duration

	lifecycle  *utils.GenericLifecycle
	subManager *utils.SubscriptionManager[protocol.LowerBoundData]

	lowerBoundsDetectors []LowerBoundDetector
	lowerBounds          *LowerBounds
	// manualBounds are configured bounds; set once before Start and read-only afterwards
	manualBounds map[protocol.LowerBoundType]ManualBound
	head         HeadSource
	headInterval time.Duration
}

func NewGenericLowerBoundProcessor(
	ctx context.Context,
	upstreamId string,
	averageSpeed float64,
	lowerBoundsDetectors []LowerBoundDetector,
) *GenericLowerBoundProcessor {
	return NewGenericLowerBoundProcessorWithDelay(
		ctx, upstreamId, averageSpeed, 15*time.Second, lowerBoundsDetectors,
	)
}

func NewGenericLowerBoundProcessorWithDelay(
	ctx context.Context,
	upstreamId string,
	averageSpeed float64,
	initialDelay time.Duration,
	lowerBoundsDetectors []LowerBoundDetector,
) *GenericLowerBoundProcessor {
	if len(lowerBoundsDetectors) == 0 {
		return nil
	}
	return newGenericLowerBoundProcessor(ctx, upstreamId, averageSpeed, initialDelay, lowerBoundsDetectors)
}

func newGenericLowerBoundProcessor(
	ctx context.Context,
	upstreamId string,
	averageSpeed float64,
	initialDelay time.Duration,
	lowerBoundsDetectors []LowerBoundDetector,
) *GenericLowerBoundProcessor {
	name := fmt.Sprintf("%s_lower_bound_service", upstreamId)
	return &GenericLowerBoundProcessor{
		upstreamId:           upstreamId,
		initialDelay:         initialDelay,
		subManager:           utils.NewSubscriptionManager[protocol.LowerBoundData](name),
		lifecycle:            utils.NewGenericLifecycle(name, ctx),
		lowerBoundsDetectors: lowerBoundsDetectors,
		lowerBounds:          NewLowerBounds(averageSpeed),
	}
}

// WithManualBounds pins the configured bound types: fixed ones are published once at Start,
// head ones as head + Value every headBoundsInterval. Their detectors are dropped, and
// detector output for them is discarded. detected is nil when there is no detection;
// manual must not be empty; head is required only for head bounds.
func WithManualBounds(
	ctx context.Context,
	upstreamId string,
	manual map[protocol.LowerBoundType]ManualBound,
	detected *GenericLowerBoundProcessor,
	head HeadSource,
) *GenericLowerBoundProcessor {
	processor := detected
	if processor == nil {
		processor = newGenericLowerBoundProcessor(ctx, upstreamId, 0, 15*time.Second, nil)
	}

	processor.manualBounds = manual
	processor.head = head
	processor.headInterval = headBoundsInterval
	processor.lowerBoundsDetectors = lo.Filter(processor.lowerBoundsDetectors, func(detector LowerBoundDetector, _ int) bool {
		keep := lo.ContainsBy(detector.SupportedTypes(), func(t protocol.LowerBoundType) bool {
			_, configured := manual[t]
			return t != protocol.UnknownBound && !configured
		})
		if !keep {
			log.Info().Msgf("upstream '%s': lower bound detection of %s skipped, bounds are configured", upstreamId, detector.SupportedTypes())
		}
		return keep
	})
	return processor
}

// WithHeadInterval overrides how often head bounds are recomputed; for tests.
func (b *GenericLowerBoundProcessor) WithHeadInterval(interval time.Duration) *GenericLowerBoundProcessor {
	b.headInterval = interval
	return b
}

func (b *GenericLowerBoundProcessor) PredictLowerBound(bt protocol.LowerBoundType, timeOffset int64) int64 {
	bound, ok := b.manualBounds[bt]
	if ok && !bound.Head {
		return bound.Value
	}
	// head bounds feed lowerBounds like detected ones, so the prediction follows the head
	predicted := b.lowerBounds.PredictNextBound(bt, timeOffset)
	if ok {
		// the live head is fresher than the last published head bound
		predicted = max(predicted, b.headBound(bt, bound.Value))
	}
	return predicted
}

// headBound is head + offset clamped to 1, or 0 while the head is unknown.
func (b *GenericLowerBoundProcessor) headBound(bt protocol.LowerBoundType, offset int64) int64 {
	if b.head == nil {
		return 0
	}
	block := b.head.GetCurrentBlock()
	height := block.Height
	if bt == protocol.SlotBound {
		height = block.Slot
	}
	if height == 0 {
		return 0
	}
	// a window wider than the chain covers it all
	return max(int64(height)+offset, 1)
}

func (b *GenericLowerBoundProcessor) Start() {
	b.lifecycle.Start(func(ctx context.Context) (func(), error) {
		headBounds := make(map[protocol.LowerBoundType]int64)
		for boundType, bound := range b.manualBounds {
			if bound.Head {
				log.Info().Msgf("upstream '%s' lower bound of type %s is head%d (configured)", b.upstreamId, boundType.String(), bound.Value)
				headBounds[boundType] = bound.Value
				continue
			}
			log.Info().Msgf("upstream '%s' lower bound of type %s is %d (configured)", b.upstreamId, boundType.String(), bound.Value)
			b.subManager.Publish(protocol.NewLowerBoundDataNow(bound.Value, boundType))
		}
		if len(headBounds) > 0 {
			if b.head == nil {
				log.Error().Msgf("upstream '%s': head lower bounds %v are configured, but there is no head", b.upstreamId, lo.Keys(headBounds))
			} else {
				go b.publishHeadBounds(ctx, headBounds)
			}
		}
		// lo.FanIn over zero channels yields a closed channel, the select below would spin on it
		if len(b.lowerBoundsDetectors) == 0 {
			return nil, nil
		}

		lowerBoundsChansArr := make([]<-chan protocol.LowerBoundData, 0, len(b.lowerBoundsDetectors))
		for _, detector := range b.lowerBoundsDetectors {
			lowerBoundsChansArr = append(lowerBoundsChansArr, b.detectLowerBound(ctx, detector))
		}
		lowerBoundChan := lo.FanIn(100, lowerBoundsChansArr...)

		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case lowerBound, ok := <-lowerBoundChan:
					if ok {
						log.Info().Msgf("upstream '%s' lower bound of type %s is %d", b.upstreamId, lowerBound.Type.String(), lowerBound.Bound)
						b.subManager.Publish(lowerBound)
					}
				}
			}
		}()
		return nil, nil
	})
}

func (b *GenericLowerBoundProcessor) Stop() {
	log.Info().Msgf("stopping lower bounds service of upstream '%s'", b.upstreamId)
	b.lifecycle.Stop()
}

func (b *GenericLowerBoundProcessor) Running() bool {
	return b.lifecycle.Running()
}

func (b *GenericLowerBoundProcessor) Subscribe(name string) *utils.Subscription[protocol.LowerBoundData] {
	return b.subManager.Subscribe(name)
}

func (b *GenericLowerBoundProcessor) detectLowerBound(
	ctx context.Context,
	detector LowerBoundDetector,
) chan protocol.LowerBoundData {
	boundsChan := make(chan protocol.LowerBoundData, 10)

	go func() {
		defer close(boundsChan)
		// delay detection the first bound
		select {
		case <-ctx.Done():
			return
		case <-time.After(b.initialDelay):
		}
		b.processBounds(ctx, detector, boundsChan)

		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(detector.Period()):
				b.processBounds(ctx, detector, boundsChan)
			}
		}
	}()

	return boundsChan
}

func (b *GenericLowerBoundProcessor) processBounds(
	ctx context.Context,
	detector LowerBoundDetector,
	boundsChan chan protocol.LowerBoundData,
) {
	bounds, err := detector.DetectLowerBound(ctx)
	if err != nil {
		log.
			Error().
			Err(err).
			Msgf(
				"couldn't detect lower bounds %s for upstream '%s'",
				detector.SupportedTypes(), b.upstreamId,
			)
		return
	}

	for _, data := range bounds {
		if _, configured := b.manualBounds[data.Type]; configured {
			continue
		}
		var bound int64
		lastBound, ok := b.lowerBounds.GetLastBound(data.Type)
		if !ok {
			bound = 0
		} else {
			bound = lastBound.Bound
		}

		if data.Bound >= bound || data.Bound == 1 {
			b.publishBound(data, boundsChan)
		}
	}
}

// publishHeadBounds publishes head + offset per type: every second until the head is known,
// then every headInterval. Like detected bounds, a value below the last one is dropped.
func (b *GenericLowerBoundProcessor) publishHeadBounds(ctx context.Context, offsets map[protocol.LowerBoundType]int64) {
	// lowerBounds keeps one bound per second, so the last published one is tracked here
	published := make(map[protocol.LowerBoundType]int64, len(offsets))
	wait := time.Duration(0)
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(time.Second, b.headInterval)
		for boundType, offset := range offsets {
			bound := b.headBound(boundType, offset)
			if bound == 0 {
				continue
			}
			wait = b.headInterval
			if bound < published[boundType] {
				continue
			}
			published[boundType] = bound
			data := protocol.NewLowerBoundDataNow(bound, boundType)
			b.lowerBounds.UpdateBound(data)
			log.Debug().Msgf("upstream '%s' lower bound of type %s is %d (head%d)", b.upstreamId, boundType.String(), bound, offset)
			b.subManager.Publish(data)
		}
	}
}

func (b *GenericLowerBoundProcessor) publishBound(data protocol.LowerBoundData, boundsChan chan protocol.LowerBoundData) {
	b.lowerBounds.UpdateBound(data)
	boundsChan <- data
}

var _ LowerBoundProcessor = (*GenericLowerBoundProcessor)(nil)
