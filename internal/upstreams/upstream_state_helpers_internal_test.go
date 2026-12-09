package upstreams

import (
	"context"
	"slices"
	"sync/atomic"

	mapset "github.com/deckarep/golang-set/v2"
	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams/event_processors"
)

// allProcessors is every processor type in enum order, which is the order
// runningProcessors returns.
var allProcessors = []event_processors.EventProcessorType{
	event_processors.BlockEventProcessorType, event_processors.HeadEventProcessorType,
	event_processors.LowerBoundEventProcessorType, event_processors.HealthValidatorProcessorType,
	event_processors.SettingsValidatorProcessorType, event_processors.LabelsProcessorType,
	event_processors.CapEventProcessorType, event_processors.MethodsEventProcessorType,
}

func testUpstreamState() protocol.UpstreamState {
	return protocol.DefaultUpstreamState(nil, mapset.NewThreadUnsafeSet[protocol.Cap](), "00012", nil, nil)
}

// processorStub is a processor that only remembers whether it runs and counts its real
// starts and stops.
type processorStub struct {
	processorType event_processors.EventProcessorType
	running       atomic.Bool
	starts        atomic.Int32
	stops         atomic.Int32
	resets        atomic.Int32
	emitter       event_processors.Emitter
	// onStart runs on every real start, with the emitter the stub was given
	onStart func(emit event_processors.Emitter)
}

func newProcessorStub(processorType event_processors.EventProcessorType) *processorStub {
	return &processorStub{processorType: processorType}
}

func (p *processorStub) Start() {
	if !p.running.CompareAndSwap(false, true) {
		return
	}
	p.starts.Add(1)
	if p.onStart != nil {
		p.onStart(p.emitter)
	}
}

func (p *processorStub) Stop() {
	if p.running.CompareAndSwap(true, false) {
		p.stops.Add(1)
	}
}

// Reset makes every stub a utils.Resetter, so a test can count the resets.
func (p *processorStub) Reset() {
	p.resets.Add(1)
}

func (p *processorStub) Running() bool {
	return p.running.Load()
}

func (p *processorStub) SetEmitter(emitter event_processors.Emitter) {
	p.emitter = emitter
}

func (p *processorStub) Type() event_processors.EventProcessorType {
	return p.processorType
}

// newStubAggregator is a real aggregator holding a stub of every processor type.
func newStubAggregator() (*event_processors.UpstreamProcessorAggregator, map[event_processors.EventProcessorType]*processorStub) {
	stubs := make(map[event_processors.EventProcessorType]*processorStub, len(allProcessors))
	processors := make([]event_processors.UpstreamStateEventProcessor, 0, len(allProcessors))
	for _, processorType := range allProcessors {
		stub := newProcessorStub(processorType)
		stubs[processorType] = stub
		processors = append(processors, stub)
	}
	return event_processors.NewUpstreamProcessorAggregator(processors), stubs
}

// roundStub is a processor stub that takes part in the admission round.
type roundStub struct {
	*processorStub
	calls atomic.Int32
	check func(ctx context.Context) []protocol.AbstractUpstreamStateEvent
}

func (r *roundStub) CheckOnce(ctx context.Context) []protocol.AbstractUpstreamStateEvent {
	r.calls.Add(1)
	if r.check == nil {
		return nil
	}
	return r.check(ctx)
}

// newRoundAggregator is newStubAggregator with the health stub replaced by one that takes
// part in the admission round with the given check.
func newRoundAggregator(
	check func(ctx context.Context) []protocol.AbstractUpstreamStateEvent,
) (*event_processors.UpstreamProcessorAggregator, map[event_processors.EventProcessorType]*processorStub, *roundStub) {
	stubs := make(map[event_processors.EventProcessorType]*processorStub, len(allProcessors))
	processors := make([]event_processors.UpstreamStateEventProcessor, 0, len(allProcessors))
	var health *roundStub
	for _, processorType := range allProcessors {
		stub := newProcessorStub(processorType)
		stubs[processorType] = stub
		if processorType == event_processors.HealthValidatorProcessorType {
			health = &roundStub{processorStub: stub, check: check}
			processors = append(processors, health)
			continue
		}
		processors = append(processors, stub)
	}
	return event_processors.NewUpstreamProcessorAggregator(processors), stubs, health
}

func runningProcessors(stubs map[event_processors.EventProcessorType]*processorStub) []event_processors.EventProcessorType {
	running := make([]event_processors.EventProcessorType, 0, len(stubs))
	for processorType, stub := range stubs {
		if stub.Running() {
			running = append(running, processorType)
		}
	}
	slices.Sort(running)
	return running
}
