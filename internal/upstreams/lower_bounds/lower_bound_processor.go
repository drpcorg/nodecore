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

type GenericLowerBoundProcessor struct {
	upstreamId   string
	initialDelay time.Duration

	lifecycle  *utils.GenericLifecycle
	subManager *utils.SubscriptionManager[protocol.LowerBoundData]

	lowerBoundsDetectors []LowerBoundDetector
	lowerBounds          *LowerBounds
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

// WithManualBounds detects the configured types with fixed and head detectors instead:
// a detector left with no other type is dropped, one with others reports only those.
// detected is nil when there is no detection; manual must not be empty.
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

	detectors := make([]LowerBoundDetector, 0, len(processor.lowerBoundsDetectors)+len(manual))
	for _, detector := range processor.lowerBoundsDetectors {
		rest := lo.Reject(detector.SupportedTypes(), func(t protocol.LowerBoundType, _ int) bool {
			_, configured := manual[t]
			return configured
		})
		if !lo.ContainsBy(rest, func(t protocol.LowerBoundType) bool { return t != protocol.UnknownBound }) {
			log.Info().Msgf("upstream '%s': lower bound detection of %s skipped, bounds are configured", upstreamId, detector.SupportedTypes())
			continue
		}
		if len(rest) < len(detector.SupportedTypes()) {
			detector = &typeFilter{LowerBoundDetector: detector, types: rest}
		}
		detectors = append(detectors, detector)
	}
	for boundType, bound := range manual {
		switch {
		case !bound.Head:
			log.Info().Msgf("upstream '%s' lower bound of type %s is %d (configured)", upstreamId, boundType.String(), bound.Value)
			detectors = append(detectors, NewFixedBoundDetector(boundType, bound.Value))
		case head == nil:
			log.Error().Msgf("upstream '%s': lower bound of type %s is head%d, but the upstream has no head", upstreamId, boundType.String(), bound.Value)
		default:
			log.Info().Msgf("upstream '%s' lower bound of type %s is head%d (configured)", upstreamId, boundType.String(), bound.Value)
			detectors = append(detectors, NewHeadBoundDetector(boundType, bound.Value, head))
		}
	}
	processor.lowerBoundsDetectors = detectors
	return processor
}

func (b *GenericLowerBoundProcessor) PredictLowerBound(bt protocol.LowerBoundType, timeOffset int64) int64 {
	return b.lowerBounds.PredictNextBound(bt, timeOffset)
}

// Reset forgets every bound this processor has published and tells its detectors to forget
// theirs. Without it a bound lower than the last one is never published again.
func (b *GenericLowerBoundProcessor) Reset() {
	b.lowerBounds.Reset()
	for _, detector := range b.lowerBoundsDetectors {
		if resetter, ok := detector.(utils.Resetter); ok {
			resetter.Reset()
		}
	}
}

func (b *GenericLowerBoundProcessor) Start() {
	b.lifecycle.Start(func(ctx context.Context) (func(), error) {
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
						// configured bounds repeat every 10s; WithManualBounds logs them once
						event := log.Info()
						if lowerBound.Kind != protocol.LowerBoundDetected {
							event = log.Debug()
						}
						event.Msgf("upstream '%s' lower bound of type %s is %d", b.upstreamId, lowerBound.Type.String(), lowerBound.Bound)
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
	if ctx.Err() != nil {
		// a cancelled detection has no verdict. Stop does not wait for it, so it can end
		// after a Reset, and publishing its result would bring back what the reset cleared
		return
	}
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

func (b *GenericLowerBoundProcessor) publishBound(data protocol.LowerBoundData, boundsChan chan protocol.LowerBoundData) {
	b.lowerBounds.UpdateBound(data)
	boundsChan <- data
}

var _ LowerBoundProcessor = (*GenericLowerBoundProcessor)(nil)
var _ utils.Resetter = (*GenericLowerBoundProcessor)(nil)
