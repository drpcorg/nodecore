package event_processors_test

import (
	"context"
	"testing"

	"github.com/drpcorg/nodecore/internal/upstreams/event_processors"
	"github.com/drpcorg/nodecore/pkg/test_utils/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type resettableLowerBoundProcessor struct {
	*mocks.LowerBoundProcessorMock
	resets int
}

func (r *resettableLowerBoundProcessor) Reset() {
	r.resets++
}

type resettableLabelsProcessor struct {
	*mocks.LabelsProcessorMock
	resets int
}

func (r *resettableLabelsProcessor) Reset() {
	r.resets++
}

type resettableMethodsProcessor struct {
	*mocks.MethodsProcessorMock
	resets int
}

func (r *resettableMethodsProcessor) Reset() {
	r.resets++
}

type resettableEventProcessor struct {
	*mocks.UpstreamStateEventProcessorMock
	resets int
}

func (r *resettableEventProcessor) Reset() {
	r.resets++
}

func TestGenericLowerBoundEventProcessorForwardsReset(t *testing.T) {
	inner := &resettableLowerBoundProcessor{LowerBoundProcessorMock: mocks.NewLowerBoundProcessorMock()}
	processor := event_processors.NewGenericLowerBoundEventProcessor(context.Background(), "upstream-1", inner)
	require.NotNil(t, processor)

	processor.Reset()

	assert.Equal(t, 1, inner.resets)
}

func TestGenericLowerBoundEventProcessorResetToleratesAProcessorWithoutMemory(t *testing.T) {
	processor := event_processors.NewGenericLowerBoundEventProcessor(context.Background(), "upstream-1", mocks.NewLowerBoundProcessorMock())
	require.NotNil(t, processor)

	assert.NotPanics(t, processor.Reset)
}

func TestLabelsEventProcessorForwardsReset(t *testing.T) {
	inner := &resettableLabelsProcessor{LabelsProcessorMock: mocks.NewLabelsProcessorMock()}
	processor := event_processors.NewLabelsEventProcessor(context.Background(), "upstream-1", inner)
	require.NotNil(t, processor)

	processor.Reset()

	assert.Equal(t, 1, inner.resets)
}

func TestLabelsEventProcessorResetToleratesAProcessorWithoutMemory(t *testing.T) {
	processor := event_processors.NewLabelsEventProcessor(context.Background(), "upstream-1", mocks.NewLabelsProcessorMock())
	require.NotNil(t, processor)

	assert.NotPanics(t, processor.Reset)
}

func TestMethodsEventProcessorForwardsReset(t *testing.T) {
	inner := &resettableMethodsProcessor{MethodsProcessorMock: mocks.NewMethodsProcessorMock()}
	processor := event_processors.NewMethodsEventProcessor(context.Background(), "upstream-1", inner)
	require.NotNil(t, processor)

	processor.Reset()

	assert.Equal(t, 1, inner.resets)
}

func TestMethodsEventProcessorResetToleratesAProcessorWithoutMemory(t *testing.T) {
	processor := event_processors.NewMethodsEventProcessor(context.Background(), "upstream-1", mocks.NewMethodsProcessorMock())
	require.NotNil(t, processor)

	assert.NotPanics(t, processor.Reset)
}

func TestUpstreamProcessorAggregatorResetCallsOnlyResetters(t *testing.T) {
	resettable := &resettableEventProcessor{
		UpstreamStateEventProcessorMock: mocks.NewUpstreamStateEventProcessorMock(event_processors.LowerBoundEventProcessorType),
	}
	// a testify mock fails the test on any call it was not told to expect
	plain := mocks.NewUpstreamStateEventProcessorMock(event_processors.LabelsProcessorType)
	aggregator := event_processors.NewUpstreamProcessorAggregator([]event_processors.UpstreamStateEventProcessor{resettable, plain})

	aggregator.Reset()

	assert.Equal(t, 1, resettable.resets)
	plain.AssertExpectations(t)
}
