package lower_bounds_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams/lower_bounds"
	"github.com/drpcorg/nodecore/pkg/test_utils/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func waitForLowerBound(t *testing.T, ch <-chan protocol.LowerBoundData, timeout time.Duration) protocol.LowerBoundData {
	t.Helper()

	select {
	case bound := <-ch:
		return bound
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for lower bound after %s", timeout)
		return protocol.LowerBoundData{}
	}
}

func assertNoLowerBound(t *testing.T, ch <-chan protocol.LowerBoundData, timeout time.Duration) {
	t.Helper()

	select {
	case bound := <-ch:
		t.Fatalf("unexpected lower bound published: %+v", bound)
	case <-time.After(timeout):
	}
}

func startService(t *testing.T, service *lower_bounds.GenericLowerBoundProcessor) chan struct{} {
	t.Helper()

	done := make(chan struct{})
	go func() {
		service.Start()
		close(done)
	}()

	require.Eventually(t, service.Running, time.Second, 10*time.Millisecond)
	return done
}

func stopService(t *testing.T, service *lower_bounds.GenericLowerBoundProcessor, done chan struct{}) {
	t.Helper()

	service.Stop()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for service to stop")
	}
}

func TestNewGenericLowerBoundServiceWithDelayDefaults(t *testing.T) {
	detector := mocks.NewLowerBoundDetectorMock()
	service := lower_bounds.NewGenericLowerBoundProcessorWithDelay(
		context.Background(),
		"up-1",
		0,
		time.Millisecond,
		[]lower_bounds.LowerBoundDetector{detector},
	)

	assert.False(t, service.Running())
	assert.Equal(t, int64(0), service.PredictLowerBound(protocol.StateBound, 0))
}

func TestNewGenericLowerBoundServiceWithDelayReturnsNilWhenNoDetectorsProvided(t *testing.T) {
	service := lower_bounds.NewGenericLowerBoundProcessorWithDelay(context.Background(), "up-1", 0, time.Millisecond, nil)

	assert.Nil(t, service)
}

func TestGenericLowerBoundServiceSubscribeReturnsSubscription(t *testing.T) {
	detector := mocks.NewLowerBoundDetectorMock()
	service := lower_bounds.NewGenericLowerBoundProcessorWithDelay(
		context.Background(),
		"up-1",
		0,
		time.Millisecond,
		[]lower_bounds.LowerBoundDetector{detector},
	)

	sub := service.Subscribe("sub-1")
	defer sub.Unsubscribe()

	require.NotNil(t, sub)
	require.NotNil(t, sub.Events)
}

func TestGenericLowerBoundServiceUsesCustomInitialDelay(t *testing.T) {
	detector := mocks.NewLowerBoundDetectorMock()
	detector.On("DetectLowerBound", mock.Anything, mock.Anything).Return([]protocol.LowerBoundData{
		protocol.NewLowerBoundData(100, 1000, protocol.StateBound),
	}, nil).Once()
	detector.On("Period").Return(time.Hour).Maybe()

	service := lower_bounds.NewGenericLowerBoundProcessorWithDelay(context.Background(), "up-1", 0, 80*time.Millisecond, []lower_bounds.LowerBoundDetector{detector})
	sub := service.Subscribe("sub-1")
	defer sub.Unsubscribe()

	done := startService(t, service)
	defer stopService(t, service, done)

	assertNoLowerBound(t, sub.Events, 30*time.Millisecond)
	event := waitForLowerBound(t, sub.Events, 200*time.Millisecond)

	assert.Equal(t, protocol.StateBound, event.Type)
	assert.Equal(t, int64(100), event.Bound)
	detector.AssertExpectations(t)
}

func TestGenericLowerBoundServicePublishesBoundsAndPredictsThem(t *testing.T) {
	now := time.Now().Unix()
	detector := mocks.NewLowerBoundDetectorMock()
	detector.On("DetectLowerBound", mock.Anything, mock.Anything).Return([]protocol.LowerBoundData{
		protocol.NewLowerBoundData(100, now, protocol.StateBound),
		protocol.NewLowerBoundData(200, now, protocol.SlotBound),
	}, nil).Once()
	detector.On("Period").Return(time.Hour).Maybe()

	service := lower_bounds.NewGenericLowerBoundProcessorWithDelay(context.Background(), "up-1", 0, time.Millisecond, []lower_bounds.LowerBoundDetector{detector})
	sub := service.Subscribe("sub-1")
	defer sub.Unsubscribe()

	done := startService(t, service)
	defer stopService(t, service, done)

	first := waitForLowerBound(t, sub.Events, 50*time.Millisecond)
	second := waitForLowerBound(t, sub.Events, 50*time.Millisecond)

	assert.Equal(t, protocol.StateBound, first.Type)
	assert.Equal(t, int64(100), first.Bound)
	assert.Equal(t, protocol.SlotBound, second.Type)
	assert.Equal(t, int64(200), second.Bound)
	assert.Equal(t, int64(100), service.PredictLowerBound(protocol.StateBound, 0))
	assert.Equal(t, int64(200), service.PredictLowerBound(protocol.SlotBound, 0))
	detector.AssertExpectations(t)
}

func TestGenericLowerBoundServicePredictLowerBoundUsesOffset(t *testing.T) {
	now := time.Now().Unix()
	detector := mocks.NewLowerBoundDetectorMock()
	detector.On("DetectLowerBound", mock.Anything, mock.Anything).Return([]protocol.LowerBoundData{
		protocol.NewLowerBoundData(100, now, protocol.StateBound),
	}, nil).Once()
	detector.On("Period").Return(time.Hour).Maybe()

	service := lower_bounds.NewGenericLowerBoundProcessorWithDelay(context.Background(), "up-1", 1, time.Millisecond, []lower_bounds.LowerBoundDetector{detector})
	sub := service.Subscribe("sub-1")
	defer sub.Unsubscribe()

	done := startService(t, service)
	defer stopService(t, service, done)

	_ = waitForLowerBound(t, sub.Events, 200*time.Millisecond)

	predicted := service.PredictLowerBound(protocol.StateBound, 10)
	assert.GreaterOrEqual(t, predicted, int64(109))
	assert.LessOrEqual(t, predicted, int64(111))
	detector.AssertExpectations(t)
}

func TestGenericLowerBoundServiceIgnoresDetectorErrorAndPublishesOnRetry(t *testing.T) {
	detector := mocks.NewLowerBoundDetectorMock()
	detector.On("DetectLowerBound", mock.Anything, mock.Anything).Return(nil, errors.New("temporary")).Once()
	detector.On("DetectLowerBound", mock.Anything, mock.Anything).Return([]protocol.LowerBoundData{
		protocol.NewLowerBoundData(101, 1001, protocol.StateBound),
	}, nil).Once()
	detector.On("DetectLowerBound", mock.Anything, mock.Anything).Return([]protocol.LowerBoundData(nil), nil).Maybe()
	detector.On("SupportedTypes").Return([]protocol.LowerBoundType{protocol.StateBound}).Maybe()
	detector.On("Period").Return(20 * time.Millisecond).Maybe()

	service := lower_bounds.NewGenericLowerBoundProcessorWithDelay(context.Background(), "up-1", 0, time.Millisecond, []lower_bounds.LowerBoundDetector{detector})
	sub := service.Subscribe("sub-1")
	defer sub.Unsubscribe()

	done := startService(t, service)
	defer stopService(t, service, done)

	event := waitForLowerBound(t, sub.Events, 300*time.Millisecond)

	assert.Equal(t, protocol.StateBound, event.Type)
	assert.Equal(t, int64(101), event.Bound)
	detector.AssertExpectations(t)
}

func TestGenericLowerBoundServiceIgnoresLowerBoundThatMovesBackwards(t *testing.T) {
	detector := mocks.NewLowerBoundDetectorMock()
	detector.On("DetectLowerBound", mock.Anything, mock.Anything).Return([]protocol.LowerBoundData{
		protocol.NewLowerBoundData(100, 1000, protocol.StateBound),
	}, nil).Once()
	detector.On("DetectLowerBound", mock.Anything, mock.Anything).Return([]protocol.LowerBoundData{
		protocol.NewLowerBoundData(99, 1001, protocol.StateBound),
	}, nil).Once()
	detector.On("DetectLowerBound", mock.Anything, mock.Anything).Return([]protocol.LowerBoundData(nil), nil).Maybe()
	detector.On("Period").Return(20 * time.Millisecond).Maybe()

	service := lower_bounds.NewGenericLowerBoundProcessorWithDelay(context.Background(), "up-1", 0, time.Millisecond, []lower_bounds.LowerBoundDetector{detector})
	sub := service.Subscribe("sub-1")
	defer sub.Unsubscribe()

	done := startService(t, service)
	defer stopService(t, service, done)

	first := waitForLowerBound(t, sub.Events, 200*time.Millisecond)

	assert.Equal(t, int64(100), first.Bound)
	assertNoLowerBound(t, sub.Events, 100*time.Millisecond)
	assert.Equal(t, int64(100), service.PredictLowerBound(protocol.StateBound, 0))
	detector.AssertExpectations(t)
}

func TestGenericLowerBoundServiceAcceptsArchivalBoundOne(t *testing.T) {
	detector := mocks.NewLowerBoundDetectorMock()
	detector.On("DetectLowerBound", mock.Anything, mock.Anything).Return([]protocol.LowerBoundData{
		protocol.NewLowerBoundData(100, 1000, protocol.StateBound),
	}, nil).Once()
	detector.On("DetectLowerBound", mock.Anything, mock.Anything).Return([]protocol.LowerBoundData{
		protocol.NewLowerBoundData(1, 1001, protocol.StateBound),
	}, nil).Once()
	detector.On("DetectLowerBound", mock.Anything, mock.Anything).Return([]protocol.LowerBoundData(nil), nil).Maybe()
	detector.On("Period").Return(20 * time.Millisecond).Maybe()

	service := lower_bounds.NewGenericLowerBoundProcessorWithDelay(context.Background(), "up-1", 0, time.Millisecond, []lower_bounds.LowerBoundDetector{detector})
	sub := service.Subscribe("sub-1")
	defer sub.Unsubscribe()

	done := startService(t, service)
	defer stopService(t, service, done)

	first := waitForLowerBound(t, sub.Events, 50*time.Millisecond)
	second := waitForLowerBound(t, sub.Events, 50*time.Millisecond)

	assert.Equal(t, int64(100), first.Bound)
	assert.Equal(t, int64(1), second.Bound)
	assert.Equal(t, int64(1), service.PredictLowerBound(protocol.StateBound, 0))
	detector.AssertExpectations(t)
}

func TestGenericLowerBoundServicePublishesBoundsFromMultipleDetectors(t *testing.T) {
	d1 := mocks.NewLowerBoundDetectorMock()
	d1.On("DetectLowerBound", mock.Anything, mock.Anything).Return([]protocol.LowerBoundData{
		protocol.NewLowerBoundData(50, 1000, protocol.StateBound),
	}, nil).Once()
	d1.On("Period").Return(time.Hour).Maybe()

	d2 := mocks.NewLowerBoundDetectorMock()
	d2.On("DetectLowerBound", mock.Anything, mock.Anything).Return([]protocol.LowerBoundData{
		protocol.NewLowerBoundData(70, 1000, protocol.SlotBound),
	}, nil).Once()
	d2.On("Period").Return(time.Hour).Maybe()

	service := lower_bounds.NewGenericLowerBoundProcessorWithDelay(context.Background(), "up-1", 0, time.Millisecond, []lower_bounds.LowerBoundDetector{d1, d2})
	sub := service.Subscribe("sub-1")
	defer sub.Unsubscribe()

	done := startService(t, service)
	defer stopService(t, service, done)

	first := waitForLowerBound(t, sub.Events, 50*time.Millisecond)
	second := waitForLowerBound(t, sub.Events, 50*time.Millisecond)

	got := map[protocol.LowerBoundType]int64{
		first.Type:  first.Bound,
		second.Type: second.Bound,
	}

	assert.Equal(t, int64(50), got[protocol.StateBound])
	assert.Equal(t, int64(70), got[protocol.SlotBound])
	d1.AssertExpectations(t)
	d2.AssertExpectations(t)
}

func TestGenericLowerBoundServiceStopStopsLifecycle(t *testing.T) {
	detector := mocks.NewLowerBoundDetectorMock()
	detector.On("DetectLowerBound", mock.Anything, mock.Anything).Return([]protocol.LowerBoundData{
		protocol.NewLowerBoundData(10, 1000, protocol.StateBound),
	}, nil).Maybe()
	detector.On("Period").Return(time.Hour).Maybe()

	service := lower_bounds.NewGenericLowerBoundProcessorWithDelay(context.Background(), "up-1", 0, time.Millisecond, []lower_bounds.LowerBoundDetector{detector})

	done := startService(t, service)
	stopService(t, service, done)

	assert.False(t, service.Running())
	detector.AssertExpectations(t)
}

func TestGenericLowerBoundServiceStopDuringInitialDelaySkipsDetection(t *testing.T) {
	detector := mocks.NewLowerBoundDetectorMock()

	service := lower_bounds.NewGenericLowerBoundProcessorWithDelay(context.Background(), "up-1", 0, 50*time.Millisecond, []lower_bounds.LowerBoundDetector{detector})

	done := startService(t, service)
	stopService(t, service, done)

	// the delay has passed: a stopped run must not have woken up to probe the node
	time.Sleep(150 * time.Millisecond)
	detector.AssertNotCalled(t, "DetectLowerBound", mock.Anything, mock.Anything)
}

func TestGenericLowerBoundServiceSecondStartDoesNotDuplicatePublishing(t *testing.T) {
	detector := mocks.NewLowerBoundDetectorMock()
	detector.On("DetectLowerBound", mock.Anything, mock.Anything).Return([]protocol.LowerBoundData{
		protocol.NewLowerBoundData(77, 1000, protocol.StateBound),
	}, nil).Once()
	detector.On("Period").Return(time.Hour).Maybe()

	service := lower_bounds.NewGenericLowerBoundProcessorWithDelay(context.Background(), "up-1", 0, time.Millisecond, []lower_bounds.LowerBoundDetector{detector})
	sub := service.Subscribe("sub-1")
	defer sub.Unsubscribe()

	done := startService(t, service)
	defer stopService(t, service, done)

	service.Start()

	event := waitForLowerBound(t, sub.Events, 200*time.Millisecond)
	assert.Equal(t, int64(77), event.Bound)
	assertNoLowerBound(t, sub.Events, 100*time.Millisecond)
	detector.AssertExpectations(t)
}

func TestWithManualBoundsSkipsFullyConfiguredDetectorsAndOverridesDetectedTypes(t *testing.T) {
	stateDetector := mocks.NewLowerBoundDetectorMock()
	stateDetector.On("SupportedTypes").Return([]protocol.LowerBoundType{protocol.StateBound, protocol.TraceBound})
	stateDetector.On("Period").Return(time.Hour).Maybe()

	blockDetector := mocks.NewLowerBoundDetectorMock()
	blockDetector.On("SupportedTypes").Return([]protocol.LowerBoundType{protocol.BlockBound, protocol.LogsBound})
	blockDetector.On("DetectLowerBound", mock.Anything, mock.Anything).Return([]protocol.LowerBoundData{
		protocol.NewLowerBoundData(50, 1000, protocol.BlockBound),
		protocol.NewLowerBoundData(60, 1000, protocol.LogsBound),
	}, nil).Once()
	blockDetector.On("Period").Return(time.Hour).Maybe()

	ctx := context.Background()
	detected := lower_bounds.NewGenericLowerBoundProcessorWithDelay(ctx, "up-1", 1, time.Millisecond, []lower_bounds.LowerBoundDetector{stateDetector, blockDetector})
	manual := map[protocol.LowerBoundType]lower_bounds.ManualBound{
		protocol.StateBound: {Value: 1}, protocol.TraceBound: {Value: 1}, protocol.BlockBound: {Value: 10},
	}
	processor := lower_bounds.WithManualBounds(ctx, "up-1", manual, detected, nil)
	sub := processor.Subscribe("sub-1")
	defer sub.Unsubscribe()
	processor.Start()
	defer processor.Stop()

	type published struct {
		bound int64
		kind  protocol.LowerBoundKind
	}
	got := make(map[protocol.LowerBoundType]published)
	for range 4 {
		event := waitForLowerBound(t, sub.Events, time.Second)
		got[event.Type] = published{event.Bound, event.Kind}
	}
	// the block detector keeps running for logs, its block output is dropped
	assert.Equal(t, map[protocol.LowerBoundType]published{
		protocol.StateBound: {1, protocol.LowerBoundFixed},
		protocol.TraceBound: {1, protocol.LowerBoundFixed},
		protocol.BlockBound: {10, protocol.LowerBoundFixed},
		protocol.LogsBound:  {60, protocol.LowerBoundDetected},
	}, got)
	assertNoLowerBound(t, sub.Events, 100*time.Millisecond)

	// configured bounds are static: a non-zero average speed must not move them
	assert.Equal(t, int64(10), processor.PredictLowerBound(protocol.BlockBound, 1000))
	assert.Equal(t, int64(1), processor.PredictLowerBound(protocol.StateBound, 1000))
	stateDetector.AssertNotCalled(t, "DetectLowerBound", mock.Anything, mock.Anything)
	blockDetector.AssertExpectations(t)
}

// resettableDetector is a detector that counts how often it was told to forget.
type resettableDetector struct {
	*mocks.LowerBoundDetectorMock
	resets int
}

func (r *resettableDetector) Reset() {
	r.resets++
}

func lowerBoundServiceReporting(t *testing.T, bounds ...int64) (*lower_bounds.GenericLowerBoundProcessor, *mocks.LowerBoundDetectorMock) {
	t.Helper()

	detector := mocks.NewLowerBoundDetectorMock()
	for index, bound := range bounds {
		// a later timestamp per report: LowerBounds ignores a repeated timestamp
		data := protocol.NewLowerBoundData(bound, time.Now().Unix()+int64(index), protocol.StateBound)
		detector.On("DetectLowerBound", mock.Anything, mock.Anything).Return([]protocol.LowerBoundData{data}, nil).Once()
	}
	detector.On("Period").Return(time.Hour).Maybe()

	service := lower_bounds.NewGenericLowerBoundProcessorWithDelay(
		context.Background(), "up-1", 0, time.Millisecond, []lower_bounds.LowerBoundDetector{detector},
	)
	return service, detector
}

func TestGenericLowerBoundServiceRejectsALowerBoundWithoutReset(t *testing.T) {
	service, _ := lowerBoundServiceReporting(t, 100, 50)
	sub := service.Subscribe("sub-1")
	defer sub.Unsubscribe()

	done := startService(t, service)
	assert.Equal(t, int64(100), waitForLowerBound(t, sub.Events, time.Second).Bound)
	stopService(t, service, done)

	done = startService(t, service)
	defer stopService(t, service, done)
	assertNoLowerBound(t, sub.Events, 60*time.Millisecond)
}

func TestGenericLowerBoundServiceAcceptsALowerBoundAfterReset(t *testing.T) {
	service, _ := lowerBoundServiceReporting(t, 100, 50)
	sub := service.Subscribe("sub-1")
	defer sub.Unsubscribe()

	done := startService(t, service)
	assert.Equal(t, int64(100), waitForLowerBound(t, sub.Events, time.Second).Bound)
	stopService(t, service, done)

	service.Reset()
	assert.Equal(t, int64(0), service.PredictLowerBound(protocol.StateBound, 0))

	done = startService(t, service)
	defer stopService(t, service, done)
	assert.Equal(t, int64(50), waitForLowerBound(t, sub.Events, time.Second).Bound)
}

func TestGenericLowerBoundServiceResetReachesItsDetectors(t *testing.T) {
	resettable := &resettableDetector{LowerBoundDetectorMock: mocks.NewLowerBoundDetectorMock()}
	plain := mocks.NewLowerBoundDetectorMock()
	service := lower_bounds.NewGenericLowerBoundProcessorWithDelay(
		context.Background(), "up-1", 0, time.Millisecond, []lower_bounds.LowerBoundDetector{resettable, plain},
	)

	service.Reset()

	assert.Equal(t, 1, resettable.resets)
}

// Stop does not wait for a detection in flight, so a reset can meet the last write of the
// run it follows.
func TestGenericLowerBoundServiceResetIsSafeAgainstALateWrite(t *testing.T) {
	detector := mocks.NewLowerBoundDetectorMock()
	detector.On("DetectLowerBound", mock.Anything, mock.Anything).Return([]protocol.LowerBoundData{
		protocol.NewLowerBoundDataNow(100, protocol.StateBound),
	}, nil).Maybe()
	detector.On("Period").Return(time.Millisecond).Maybe()
	service := lower_bounds.NewGenericLowerBoundProcessorWithDelay(
		context.Background(), "up-1", 0, time.Millisecond, []lower_bounds.LowerBoundDetector{detector},
	)

	for range 20 {
		done := startService(t, service)
		time.Sleep(2 * time.Millisecond)
		stopService(t, service, done)

		service.Reset()
		service.PredictLowerBound(protocol.StateBound, 0)
	}
}

// lateDetector answers only after its run was stopped, the way a detection in flight does:
// Stop cancels the context and does not wait for it.
type lateDetector struct {
	entered  chan struct{}
	returned chan struct{}
}

func (l *lateDetector) DetectLowerBound(ctx context.Context, _ protocol.CurrentLowerBounds) ([]protocol.LowerBoundData, error) {
	close(l.entered)
	<-ctx.Done()
	defer close(l.returned)
	return []protocol.LowerBoundData{protocol.NewLowerBoundDataNow(100, protocol.StateBound)}, nil
}

func (l *lateDetector) SupportedTypes() []protocol.LowerBoundType {
	return []protocol.LowerBoundType{protocol.StateBound}
}

func (l *lateDetector) Period() time.Duration {
	return time.Hour
}

// What a cancelled detection returns is not a verdict about the node. Written after a reset
// it would bring back the memory the reset has just cleared.
func TestGenericLowerBoundServiceDropsTheResultOfACancelledDetection(t *testing.T) {
	detector := &lateDetector{entered: make(chan struct{}), returned: make(chan struct{})}
	service := lower_bounds.NewGenericLowerBoundProcessorWithDelay(
		context.Background(), "up-1", 0, time.Millisecond, []lower_bounds.LowerBoundDetector{detector},
	)
	sub := service.Subscribe("sub-1")
	defer sub.Unsubscribe()

	done := startService(t, service)
	<-detector.entered
	stopService(t, service, done)
	<-detector.returned

	assertNoLowerBound(t, sub.Events, 60*time.Millisecond)
	assert.Equal(t, int64(0), service.PredictLowerBound(protocol.StateBound, 0))
}

// stepDetector runs one detection per result the test sends.
type stepDetector struct {
	results chan []protocol.LowerBoundData
}

func newStepDetector() *stepDetector {
	return &stepDetector{results: make(chan []protocol.LowerBoundData)}
}

func (d *stepDetector) DetectLowerBound(ctx context.Context, _ protocol.CurrentLowerBounds) ([]protocol.LowerBoundData, error) {
	select {
	case results := <-d.results:
		return results, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (d *stepDetector) SupportedTypes() []protocol.LowerBoundType {
	return []protocol.LowerBoundType{protocol.StateBound}
}

func (d *stepDetector) Period() time.Duration {
	return time.Millisecond
}

// retestingStepDetector re-tests the state bound: it records the bound in use it was given to split at.
type retestingStepDetector struct {
	*stepDetector
	current chan int64
}

func newRetestingStepDetector() *retestingStepDetector {
	return &retestingStepDetector{stepDetector: newStepDetector(), current: make(chan int64, 10)}
}

func (d *retestingStepDetector) RetestedType() protocol.LowerBoundType {
	return protocol.StateBound
}

func (d *retestingStepDetector) DetectLowerBound(ctx context.Context, current protocol.CurrentLowerBounds) ([]protocol.LowerBoundData, error) {
	if bound := current.Bound(protocol.StateBound); bound > 0 {
		d.current <- bound
	}
	return d.stepDetector.DetectLowerBound(ctx, current)
}

func startLiveBoundService(t *testing.T, detector lower_bounds.LowerBoundDetector) (*lower_bounds.GenericLowerBoundProcessor, <-chan protocol.LowerBoundData) {
	t.Helper()
	service := lower_bounds.NewGenericLowerBoundProcessorWithDelay(context.Background(), "up-1", 0, time.Millisecond, []lower_bounds.LowerBoundDetector{detector})
	sub := service.Subscribe(t.Name())
	t.Cleanup(sub.Unsubscribe)
	done := startService(t, service)
	t.Cleanup(func() { stopService(t, service, done) })
	return service, sub.Events
}

func liveStateBound(bound int64) protocol.LowerBoundData {
	data := protocol.NewLowerBoundDataNow(bound, protocol.StateBound)
	data.Kind = protocol.LowerBoundLive
	return data
}

// detected 100, then a failed request raises the bound to 5000
func startWithLiveBound(t *testing.T, detector lower_bounds.LowerBoundDetector, results chan []protocol.LowerBoundData) (*lower_bounds.GenericLowerBoundProcessor, <-chan protocol.LowerBoundData) {
	t.Helper()
	service, events := startLiveBoundService(t, detector)
	results <- []protocol.LowerBoundData{protocol.NewLowerBoundData(100, 1000, protocol.StateBound)}
	require.Equal(t, int64(100), waitForLowerBound(t, events, time.Second).Bound)
	service.UpdateLiveBound(liveStateBound(5000))
	require.Equal(t, int64(5000), waitForLowerBound(t, events, time.Second).Bound)
	return service, events
}

func TestGenericLowerBoundServiceLiveBoundOnlyRaises(t *testing.T) {
	detector := newStepDetector()
	service, events := startWithLiveBound(t, detector, detector.results)

	assert.Equal(t, int64(5000), service.PredictLowerBound(protocol.StateBound, 0))
	service.UpdateLiveBound(liveStateBound(4000))
	assertNoLowerBound(t, events, 50*time.Millisecond)
	assert.Equal(t, int64(5000), service.PredictLowerBound(protocol.StateBound, 0))
}

func TestGenericLowerBoundServiceRetestingDetectorSplitsAtLiveBoundAndMayLowerIt(t *testing.T) {
	detector := newRetestingStepDetector()
	service, events := startLiveBoundService(t, detector)
	detector.results <- []protocol.LowerBoundData{protocol.NewLowerBoundData(100, 1000, protocol.StateBound)}
	require.Equal(t, int64(100), waitForLowerBound(t, events, time.Second).Bound)
	require.Equal(t, int64(100), <-detector.current, "the next search splits at the detected bound")

	service.UpdateLiveBound(liveStateBound(5000))
	require.Equal(t, int64(5000), waitForLowerBound(t, events, time.Second).Bound)

	// that search split at 100, before the failed request: its lower result doesn't replace the live bound
	detector.results <- []protocol.LowerBoundData{protocol.NewLowerBoundData(1000, 1001, protocol.StateBound)}
	assertNoLowerBound(t, events, 100*time.Millisecond)

	// the next one splits at the live bound and found data below it: the failed block has data again
	require.Equal(t, int64(5000), <-detector.current)
	detector.results <- []protocol.LowerBoundData{protocol.NewLowerBoundData(1000, 1002, protocol.StateBound)}
	assert.Equal(t, int64(1000), waitForLowerBound(t, events, time.Second).Bound)
	assert.Equal(t, int64(1000), service.PredictLowerBound(protocol.StateBound, 0))
}

func TestGenericLowerBoundServiceRetestingDetectorMayLowerDetectedBound(t *testing.T) {
	detector := newRetestingStepDetector()
	service, events := startLiveBoundService(t, detector)
	detector.results <- []protocol.LowerBoundData{protocol.NewLowerBoundData(5000, 1000, protocol.StateBound)}
	require.Equal(t, int64(5000), waitForLowerBound(t, events, time.Second).Bound)

	detector.results <- []protocol.LowerBoundData{protocol.NewLowerBoundData(1000, 1001, protocol.StateBound)}
	assert.Equal(t, int64(1000), waitForLowerBound(t, events, time.Second).Bound)
	assert.Equal(t, int64(5000), <-detector.current)
	assert.Equal(t, int64(1000), service.PredictLowerBound(protocol.StateBound, 0))
}

func TestGenericLowerBoundServiceKeepsLiveBoundOfTypeNotRetested(t *testing.T) {
	detector := newRetestingStepDetector()
	service, events := startLiveBoundService(t, detector)
	detector.results <- []protocol.LowerBoundData{
		protocol.NewLowerBoundData(100, 1000, protocol.StateBound),
		protocol.NewLowerBoundData(100, 1000, protocol.TraceBound),
	}
	waitForLowerBound(t, events, time.Second)
	waitForLowerBound(t, events, time.Second)
	trace := protocol.NewLowerBoundDataNow(5000, protocol.TraceBound)
	trace.Kind = protocol.LowerBoundLive
	service.UpdateLiveBound(trace)
	require.Equal(t, int64(5000), waitForLowerBound(t, events, time.Second).Bound)

	// the state search can't re-test trace data, so a lower trace bound doesn't replace the live one
	detector.results <- []protocol.LowerBoundData{
		protocol.NewLowerBoundData(1000, 1001, protocol.StateBound),
		protocol.NewLowerBoundData(1000, 1001, protocol.TraceBound),
	}
	assert.Equal(t, protocol.StateBound, waitForLowerBound(t, events, time.Second).Type)
	assertNoLowerBound(t, events, 100*time.Millisecond)
	assert.Equal(t, int64(5000), service.PredictLowerBound(protocol.TraceBound, 0))
}

func TestGenericLowerBoundServiceKeepsLiveBoundWithoutRetest(t *testing.T) {
	detector := newStepDetector()
	service, events := startWithLiveBound(t, detector, detector.results)

	detector.results <- []protocol.LowerBoundData{protocol.NewLowerBoundData(1000, 1001, protocol.StateBound)}
	assertNoLowerBound(t, events, 100*time.Millisecond)
	detector.results <- []protocol.LowerBoundData{protocol.NewLowerBoundData(1, 1002, protocol.StateBound)}
	assertNoLowerBound(t, events, 100*time.Millisecond)
	assert.Equal(t, int64(5000), service.PredictLowerBound(protocol.StateBound, 0))
}

func TestGenericLowerBoundServiceTakesHigherDetectedBoundOverLive(t *testing.T) {
	detector := newStepDetector()
	service, events := startWithLiveBound(t, detector, detector.results)

	detector.results <- []protocol.LowerBoundData{protocol.NewLowerBoundData(6000, 1001, protocol.StateBound)}
	assert.Equal(t, int64(6000), waitForLowerBound(t, events, time.Second).Bound)
	assert.Equal(t, int64(6000), service.PredictLowerBound(protocol.StateBound, 0))
}
