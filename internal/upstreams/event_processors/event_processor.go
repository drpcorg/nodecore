package event_processors

import (
	"context"
	"sync"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams/validations"
	"github.com/drpcorg/nodecore/pkg/utils"
)

type EventProcessorType int

const (
	BlockEventProcessorType EventProcessorType = iota
	HeadEventProcessorType
	LowerBoundEventProcessorType
	HealthValidatorProcessorType
	SettingsValidatorProcessorType
	LabelsProcessorType
	CapEventProcessorType
	MethodsEventProcessorType
)

type UpstreamStateEventProcessor interface {
	utils.Lifecycle

	SetEmitter(emitter Emitter)
	Type() EventProcessorType
}

type Emitter func(event protocol.AbstractUpstreamStateEvent)

// AdmissionCheck is a processor whose check is run once before the upstream is admitted. It
// returns the ordinary state events its periodic run would emit for the same answers. Which
// checks make up the admission round is decided by which processors implement it.
type AdmissionCheck interface {
	CheckOnce(ctx context.Context) []protocol.AbstractUpstreamStateEvent
}

// UpstreamProcessorAggregator is driven by the upstream's state loop, and for a moment at
// the end also by the teardown of the upstream's Stop. It needs no lock of its own: a
// processor's lifecycle is idempotent, and each processor's start returns the undo of the
// nested processor it owns, so its lifecycle switches both as one transition (see
// utils.StartFunc).
type UpstreamProcessorAggregator struct {
	eventProcessors map[EventProcessorType]UpstreamStateEventProcessor
}

func (u *UpstreamProcessorAggregator) SetEmitter(emitter Emitter) {
	for _, eventProcessor := range u.eventProcessors {
		eventProcessor.SetEmitter(emitter)
	}
}

func (u *UpstreamProcessorAggregator) UpdateHead(data BlockUpdateData) {
	if processor, ok := u.eventProcessors[HeadEventProcessorType]; ok {
		if headProcessor, ok := processor.(BlockEventProcessor); ok {
			headProcessor.UpdateBlock(data)
		}
	}
}

func (u *UpstreamProcessorAggregator) UpdateBlock(data BlockUpdateData) {
	if processor, ok := u.eventProcessors[BlockEventProcessorType]; ok {
		if blockProcessor, ok := processor.(BlockEventProcessor); ok {
			blockProcessor.UpdateBlock(data)
		}
	}
}

func (u *UpstreamProcessorAggregator) PredictLowerBound(boundType protocol.LowerBoundType, timeOffset int64) int64 {
	processor, ok := u.eventProcessors[LowerBoundEventProcessorType]
	if !ok {
		return 0
	}
	lowerBoundProcessor, ok := processor.(interface {
		PredictLowerBound(protocol.LowerBoundType, int64) int64
	})
	if !ok {
		return 0
	}
	return lowerBoundProcessor.PredictLowerBound(boundType, timeOffset)
}

// UpdateLiveLowerBound hands a bound from a failed request to the lower-bound processor; false if there is none.
func (u *UpstreamProcessorAggregator) UpdateLiveLowerBound(data protocol.LowerBoundData) bool {
	processor, ok := u.eventProcessors[LowerBoundEventProcessorType]
	if !ok {
		return false
	}
	live, ok := processor.(interface{ UpdateLiveBound(protocol.LowerBoundData) })
	if !ok {
		return false
	}
	live.UpdateLiveBound(data)
	return true
}

func (u *UpstreamProcessorAggregator) ValidateSettings(ctx context.Context) (validations.ValidationSettingResult, bool) {
	if processor, ok := u.eventProcessors[SettingsValidatorProcessorType]; ok {
		if settingsProcessor, ok := processor.(SettingsEventProcessor); ok {
			return settingsProcessor.Validate(ctx), true
		}
	}
	return validations.UnknownResult, false
}

func (u *UpstreamProcessorAggregator) StartProcessor(processorType EventProcessorType) {
	if processor, ok := u.eventProcessors[processorType]; ok {
		processor.Start()
	}
}

func (u *UpstreamProcessorAggregator) StopProcessor(processorType EventProcessorType) {
	if processor, ok := u.eventProcessors[processorType]; ok {
		processor.Stop()
	}
}

// RunAdmissionRound runs the check of every processor that has one, concurrently, waits for
// all of them and returns their events together. The round has no deadline of its own: every
// check bounds its requests itself. The processors are not started by it.
func (u *UpstreamProcessorAggregator) RunAdmissionRound(ctx context.Context) []protocol.AbstractUpstreamStateEvent {
	var (
		checks sync.WaitGroup
		mu     sync.Mutex
		events []protocol.AbstractUpstreamStateEvent
	)
	for _, eventProcessor := range u.eventProcessors {
		check, ok := eventProcessor.(AdmissionCheck)
		if !ok {
			continue
		}
		checks.Go(func() {
			found := check.CheckOnce(ctx)

			mu.Lock()
			defer mu.Unlock()
			events = append(events, found...)
		})
	}
	checks.Wait()

	return events
}

// Reset tells every processor that remembers the node to forget it. The state loop calls it
// right before the upstream is admitted, while those processors are stopped.
func (u *UpstreamProcessorAggregator) Reset() {
	for _, eventProcessor := range u.eventProcessors {
		if resetter, ok := eventProcessor.(utils.Resetter); ok {
			resetter.Reset()
		}
	}
}

func (u *UpstreamProcessorAggregator) IsHealthProcessorDisabled() bool {
	_, ok := u.eventProcessors[HealthValidatorProcessorType]
	return !ok
}

func NewUpstreamProcessorAggregator(
	eventProcessors []UpstreamStateEventProcessor,
) *UpstreamProcessorAggregator {
	processorsMap := make(map[EventProcessorType]UpstreamStateEventProcessor, len(eventProcessors))

	for _, eventProcessor := range eventProcessors {
		if eventProcessor == nil {
			continue
		}
		processorsMap[eventProcessor.Type()] = eventProcessor
	}

	return &UpstreamProcessorAggregator{
		eventProcessors: processorsMap,
	}
}
