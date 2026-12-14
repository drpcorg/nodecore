package event_processors_test

import (
	"context"
	"testing"
	"time"

	mapset "github.com/deckarep/golang-set/v2"
	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams/event_processors"
	"github.com/drpcorg/nodecore/internal/upstreams/validations"
	"github.com/drpcorg/nodecore/pkg/test_utils/mocks"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func newHealthProcessorAnswering(t *testing.T, status protocol.AvailabilityStatus) *event_processors.GenericHealthEventProcessor {
	t.Helper()

	validator := mocks.NewHealthValidatorMock()
	validator.On("Validate", mock.Anything).Return(status)
	processor := event_processors.NewGenericHealthEventProcessor(
		context.Background(),
		"upstream-1",
		testUpstreamOptions(),
		validations.NewHealthValidationProcessor([]validations.Validator[protocol.AvailabilityStatus]{validator}),
	)
	require.NotNil(t, processor)
	return processor
}

func TestGenericHealthEventProcessorCheckOnceReturnsTheVerdict(t *testing.T) {
	processor := newHealthProcessorAnswering(t, protocol.Syncing)

	events := processor.CheckOnce(context.Background())

	require.Len(t, events, 1)
	statusEvent, ok := events[0].(*protocol.StatusUpstreamStateEvent)
	require.True(t, ok)
	assert.Equal(t, protocol.Syncing, statusEvent.Status)
	assert.False(t, processor.Running(), "a one-shot check starts nothing")
}

// A cancelled probe reads as Unavailable, which is not a verdict about the node.
func TestGenericHealthEventProcessorCheckOnceHasNoVerdictOnACancelledContext(t *testing.T) {
	processor := newHealthProcessorAnswering(t, protocol.Unavailable)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	assert.Empty(t, processor.CheckOnce(ctx))
}

func TestLabelsEventProcessorCheckOnceReturnsOneEventPerLabel(t *testing.T) {
	labelsProcessor := mocks.NewLabelsProcessorMock()
	labelsProcessor.On("DetectOnce", mock.Anything).
		Return([]lo.Tuple2[string, string]{lo.T2("client_type", "geth"), lo.T2("archive", "true")}).Once()
	processor := event_processors.NewLabelsEventProcessor(context.Background(), "upstream-1", labelsProcessor)

	events := processor.CheckOnce(context.Background())

	detected := lo.Map(events, func(event protocol.AbstractUpstreamStateEvent, _ int) lo.Tuple2[string, string] {
		labelsEvent, ok := event.(*protocol.LabelsUpstreamStateEvent)
		require.True(t, ok)
		return labelsEvent.Labels
	})
	assert.ElementsMatch(t, []lo.Tuple2[string, string]{lo.T2("client_type", "geth"), lo.T2("archive", "true")}, detected)
	labelsProcessor.AssertExpectations(t)
}

func TestMethodsEventProcessorCheckOnceReturnsTheUnsupportedSet(t *testing.T) {
	methodsProcessor := mocks.NewMethodsProcessorMock()
	methodsProcessor.On("DetectOnce", mock.Anything).Return(mapset.NewThreadUnsafeSet("eth_call"), true).Once()
	processor := event_processors.NewMethodsEventProcessor(context.Background(), "upstream-1", methodsProcessor)

	events := processor.CheckOnce(context.Background())

	require.Len(t, events, 1)
	methodsEvent, ok := events[0].(*protocol.UnsupportedMethodsUpstreamStateEvent)
	require.True(t, ok)
	assert.True(t, mapset.NewThreadUnsafeSet("eth_call").Equal(methodsEvent.Methods))
}

// "No detector has an answer" is not "everything is supported": it must leave the method
// set alone.
func TestMethodsEventProcessorCheckOnceReturnsNothingWithoutAnAnswer(t *testing.T) {
	methodsProcessor := mocks.NewMethodsProcessorMock()
	methodsProcessor.On("DetectOnce", mock.Anything).Return(nil, false).Once()
	processor := event_processors.NewMethodsEventProcessor(context.Background(), "upstream-1", methodsProcessor)

	assert.Empty(t, processor.CheckOnce(context.Background()))
}

// barrierCheck is a processor whose check returns only after every check of the round has
// started, which a round that runs its checks one after another can never satisfy.
type barrierCheck struct {
	*mocks.UpstreamStateEventProcessorMock
	started chan<- struct{}
	release <-chan struct{}
	event   protocol.AbstractUpstreamStateEvent
}

func (b *barrierCheck) CheckOnce(context.Context) []protocol.AbstractUpstreamStateEvent {
	b.started <- struct{}{}
	select {
	case <-b.release:
		return []protocol.AbstractUpstreamStateEvent{b.event}
	case <-time.After(time.Second):
		return nil
	}
}

func TestUpstreamProcessorAggregatorRunAdmissionRoundRunsTheChecksConcurrently(t *testing.T) {
	started := make(chan struct{}, 3)
	release := make(chan struct{})
	events := []protocol.AbstractUpstreamStateEvent{
		&protocol.StatusUpstreamStateEvent{Status: protocol.Available},
		&protocol.LabelsUpstreamStateEvent{Labels: lo.T2("client_type", "geth")},
		&protocol.UnsupportedMethodsUpstreamStateEvent{Methods: mapset.NewThreadUnsafeSet("eth_call")},
	}
	processorTypes := []event_processors.EventProcessorType{
		event_processors.HealthValidatorProcessorType,
		event_processors.LabelsProcessorType,
		event_processors.MethodsEventProcessorType,
	}
	processors := make([]event_processors.UpstreamStateEventProcessor, 0, len(events))
	for index, event := range events {
		processors = append(processors, &barrierCheck{
			UpstreamStateEventProcessorMock: mocks.NewUpstreamStateEventProcessorMock(processorTypes[index]),
			started:                         started,
			release:                         release,
			event:                           event,
		})
	}
	aggregator := event_processors.NewUpstreamProcessorAggregator(processors)
	go func() {
		for range processors {
			<-started
		}
		close(release)
	}()

	result := aggregator.RunAdmissionRound(context.Background())

	assert.ElementsMatch(t, events, result)
}

func TestUpstreamProcessorAggregatorRunAdmissionRoundSkipsOtherProcessors(t *testing.T) {
	aggregator := event_processors.NewUpstreamProcessorAggregator([]event_processors.UpstreamStateEventProcessor{
		mocks.NewUpstreamStateEventProcessorMock(event_processors.HeadEventProcessorType),
		mocks.NewUpstreamStateEventProcessorMock(event_processors.LowerBoundEventProcessorType),
	})

	assert.Empty(t, aggregator.RunAdmissionRound(context.Background()))
}

func TestUpstreamProcessorAggregatorRunAdmissionRoundWithoutProcessors(t *testing.T) {
	aggregator := event_processors.NewUpstreamProcessorAggregator(nil)

	assert.Empty(t, aggregator.RunAdmissionRound(context.Background()))
}
