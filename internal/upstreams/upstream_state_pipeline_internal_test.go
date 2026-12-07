package upstreams

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams/event_processors"
	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/nodecore/pkg/utils"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func startTestPipelineOn(
	t *testing.T,
	aggregator *event_processors.UpstreamProcessorAggregator,
	reducer *upstreamStateReducer,
	pauseHead bool,
) (*upstreamStatePipeline, *utils.Subscription[protocol.UpstreamEvent]) {
	t.Helper()
	pipeline := newUpstreamStatePipeline("id", chains.ETHEREUM, testUpstreamState(), reducer, aggregator, newProcessorRequirements(pauseHead))
	sub := pipeline.subscribe(t.Name())

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go pipeline.run(ctx)

	return pipeline, sub
}

func startTestPipeline(
	t *testing.T,
	reducer *upstreamStateReducer,
	pauseHead bool,
) (*upstreamStatePipeline, map[event_processors.EventProcessorType]*processorStub, *utils.Subscription[protocol.UpstreamEvent]) {
	t.Helper()
	aggregator, stubs := newStubAggregator()
	pipeline, sub := startTestPipelineOn(t, aggregator, reducer, pauseHead)
	return pipeline, stubs, sub
}

func nextEvent(t *testing.T, sub *utils.Subscription[protocol.UpstreamEvent]) protocol.UpstreamEvent {
	t.Helper()

	select {
	case event := <-sub.Events:
		return event
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for upstream event")
		return protocol.UpstreamEvent{}
	}
}

func noEvent(t *testing.T, sub *utils.Subscription[protocol.UpstreamEvent]) {
	t.Helper()

	select {
	case event := <-sub.Events:
		t.Fatalf("unexpected upstream event: %#v", event)
	case <-time.After(60 * time.Millisecond):
	}
}

func TestPipelineStartsOnlyTheSettingsValidatorWhileOut(t *testing.T) {
	_, stubs, sub := startTestPipeline(t, newTestReducer(t), true)

	require.Eventually(t, func() bool { return stubs[event_processors.SettingsValidatorProcessorType].running.Load() }, time.Second, 5*time.Millisecond)
	assert.Equal(t, []event_processors.EventProcessorType{event_processors.SettingsValidatorProcessorType}, runningProcessors(stubs))
	noEvent(t, sub)
}

func TestPipelineAnnouncesAdmissionBeforeWhatStartedProcessorsEmit(t *testing.T) {
	aggregator, stubs := newStubAggregator()
	stubs[event_processors.LabelsProcessorType].onStart = func(emit event_processors.Emitter) {
		emit(&protocol.LabelsUpstreamStateEvent{Labels: lo.T2("region", "us-east-1")})
	}
	pipeline, sub := startTestPipelineOn(t, aggregator, newTestReducer(t), true)

	pipeline.emit(&protocol.ValidUpstreamStateEvent{})

	assert.IsType(t, &protocol.ValidUpstreamEvent{}, nextEvent(t, sub).EventType)
	assert.Equal(t, allProcessors, runningProcessors(stubs), "processors are started before admission is announced")
	assert.IsType(t, &protocol.StateUpstreamEvent{}, nextEvent(t, sub).EventType)
}

func TestPipelineStopsProcessorsBeforeAnnouncingRemoval(t *testing.T) {
	pipeline, stubs, sub := startTestPipeline(t, newTestReducer(t), true)
	pipeline.emit(&protocol.ValidUpstreamStateEvent{})
	nextEvent(t, sub)

	pipeline.emit(&protocol.FatalErrorUpstreamStateEvent{})

	assert.IsType(t, &protocol.RemoveUpstreamEvent{}, nextEvent(t, sub).EventType)
	assert.Equal(t, []event_processors.EventProcessorType{event_processors.SettingsValidatorProcessorType}, runningProcessors(stubs))
}

func TestPipelineStoresWhileOutAndPublishesOnReturn(t *testing.T) {
	pipeline, _, sub := startTestPipeline(t, newTestReducer(t), true)

	pipeline.emit(&protocol.StatusUpstreamStateEvent{Status: protocol.Unavailable})
	require.Eventually(t, func() bool {
		return pipeline.state().Status == protocol.Unavailable
	}, time.Second, 5*time.Millisecond, "the state is stored while the upstream is out")
	noEvent(t, sub)

	pipeline.emit(&protocol.ValidUpstreamStateEvent{})
	validEvent, ok := nextEvent(t, sub).EventType.(*protocol.ValidUpstreamEvent)
	require.True(t, ok)
	assert.Equal(t, protocol.Unavailable, validEvent.State.Status)
}

func TestPipelineStartsNothingOnACancelledContext(t *testing.T) {
	aggregator, stubs := newStubAggregator()
	pipeline := newUpstreamStatePipeline("id", chains.ETHEREUM, testUpstreamState(), newTestReducer(t), aggregator, newProcessorRequirements(true))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	pipeline.run(ctx)

	assert.Empty(t, runningProcessors(stubs))
}

func TestPipelineActsOnNoEventOnceTheContextIsCancelled(t *testing.T) {
	// a select with the cancelled context and a queued event both ready picks at random,
	// so one round proves little: without the guard about half of them act on the event
	for range 30 {
		ctx, cancel := context.WithCancel(context.Background())
		reducer := &upstreamStateReducer{upstreamId: "id", handlers: []eventHandler{
			on(func(state protocol.UpstreamState, _ *protocol.HeadUpstreamStateEvent) stateChange {
				cancel()
				return stateUnchanged(state)
			}),
		}}
		aggregator, stubs := newStubAggregator()
		pipeline := newUpstreamStatePipeline("id", chains.ETHEREUM, testUpstreamState(), reducer, aggregator, newProcessorRequirements(true))
		pipeline.emit(&protocol.HeadUpstreamStateEvent{})
		pipeline.emit(&protocol.ValidUpstreamStateEvent{})

		pipeline.run(ctx)

		require.False(t, reducer.admitted, "the verdict queued behind the cancellation must not be acted on")
		require.Equal(t, []event_processors.EventProcessorType{event_processors.SettingsValidatorProcessorType}, runningProcessors(stubs))
	}
}

func TestPipelinePausesTheHeadOnASyncingVerdict(t *testing.T) {
	pipeline, stubs, sub := startTestPipeline(t, newTestReducer(t), true)
	head := stubs[event_processors.HeadEventProcessorType]
	pipeline.emit(&protocol.ValidUpstreamStateEvent{})
	nextEvent(t, sub)

	pipeline.emit(&protocol.StatusUpstreamStateEvent{Status: protocol.Syncing})
	nextEvent(t, sub)
	assert.False(t, head.running.Load(), "the head is stopped before the status is published")

	pipeline.emit(&protocol.StatusUpstreamStateEvent{Status: protocol.Immature})
	nextEvent(t, sub)
	assert.True(t, head.running.Load())
	assert.Equal(t, int32(2), head.starts.Load())
}

func TestPipelineEmitsDelayedEvents(t *testing.T) {
	var handled atomic.Int32
	reducer := &upstreamStateReducer{upstreamId: "id", admitted: true, handlers: []eventHandler{
		on(func(state protocol.UpstreamState, _ *protocol.BanMethodUpstreamStateEvent) stateChange {
			change := stateUnchanged(state)
			change.later = []delayedEvent{{after: 20 * time.Millisecond, event: &protocol.UnbanMethodUpstreamStateEvent{Method: "eth_call"}}}
			return change
		}),
		on(func(state protocol.UpstreamState, _ *protocol.UnbanMethodUpstreamStateEvent) stateChange {
			handled.Add(1)
			return stateUnchanged(state)
		}),
	}}
	pipeline, _, _ := startTestPipeline(t, reducer, false)

	pipeline.emit(&protocol.BanMethodUpstreamStateEvent{Method: "eth_call"})

	require.Eventually(t, func() bool { return handled.Load() == 1 }, time.Second, 5*time.Millisecond)
}

func TestPipelineSurvivesAnEventWithoutHandler(t *testing.T) {
	// a table with the Status line only, so a head event has no handler
	availability := newAvailabilityRule(protocol.Available, 6)
	reducer := &upstreamStateReducer{upstreamId: "id", admitted: true, handlers: []eventHandler{on(availability.probeVerdict)}}
	pipeline, _, sub := startTestPipeline(t, reducer, false)

	pipeline.emit(&protocol.HeadUpstreamStateEvent{HeadData: protocol.NewBlockWithHeight(1)})
	noEvent(t, sub)

	pipeline.emit(&protocol.StatusUpstreamStateEvent{Status: protocol.Unavailable})
	assert.IsType(t, &protocol.StateUpstreamEvent{}, nextEvent(t, sub).EventType)
}

func TestPipelinePublishesWithTheUpstreamIdAndChain(t *testing.T) {
	pipeline, _, sub := startTestPipeline(t, newTestReducer(t), false)

	pipeline.emit(&protocol.ValidUpstreamStateEvent{})

	event := nextEvent(t, sub)
	assert.Equal(t, "id", event.Id)
	assert.Equal(t, chains.ETHEREUM, event.Chain)
}
