package labels_test

import (
	"context"
	"github.com/stretchr/testify/mock"
	"testing"
	"time"

	"github.com/drpcorg/nodecore/internal/upstreams/labels"
	"github.com/drpcorg/nodecore/pkg/test_utils/mocks"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func waitForLabel(t *testing.T, ch <-chan lo.Tuple2[string, string], timeout time.Duration) lo.Tuple2[string, string] {
	t.Helper()

	select {
	case label := <-ch:
		return label
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for label after %s", timeout)
		return lo.Tuple2[string, string]{}
	}
}

func assertNoLabel(t *testing.T, ch <-chan lo.Tuple2[string, string], timeout time.Duration) {
	t.Helper()

	select {
	case label := <-ch:
		t.Fatalf("unexpected label published: %+v", label)
	case <-time.After(timeout):
	}
}

func startLabelsProcessor(t *testing.T, processor *labels.GenericLabelsProcessor) {
	t.Helper()

	processor.Start()
	require.Eventually(t, processor.Running, time.Second, 10*time.Millisecond)
}

func stopLabelsProcessor(t *testing.T, processor *labels.GenericLabelsProcessor) {
	t.Helper()

	processor.Stop()
	require.Eventually(t, func() bool { return !processor.Running() }, time.Second, 10*time.Millisecond)
}

func TestNewGenericLabelsProcessorImplementsLabelsProcessor(t *testing.T) {
	detector := mocks.NewLabelsDetectorMock()
	processor := labels.NewGenericLabelsProcessor(context.Background(), "up-1", []labels.LabelsDetector{detector}, time.Second)

	require.NotNil(t, processor)

	var labelProcessor labels.LabelsProcessor = processor
	assert.NotNil(t, labelProcessor)
	assert.False(t, processor.Running())
}

func TestNewGenericLabelsProcessorReturnsNilWhenNoDetectorsProvided(t *testing.T) {
	processor := labels.NewGenericLabelsProcessor(context.Background(), "up-1", nil, time.Second)

	assert.Nil(t, processor)
}

func TestGenericLabelsProcessorSubscribeReturnsSubscription(t *testing.T) {
	detector := mocks.NewLabelsDetectorMock()
	processor := labels.NewGenericLabelsProcessor(context.Background(), "up-1", []labels.LabelsDetector{detector}, time.Second)

	sub := processor.Subscribe("sub-1")
	defer sub.Unsubscribe()

	require.NotNil(t, sub)
	require.NotNil(t, sub.Events)
}

func TestGenericLabelsProcessorPublishesLabelsOnStart(t *testing.T) {
	detector := mocks.NewLabelsDetectorMock()
	detector.On("DetectLabels", mock.Anything).Return(map[string]string{
		"client_version": "1.18.23",
		"client_type":    "solana",
	}).Once()

	processor := labels.NewGenericLabelsProcessor(context.Background(), "up-1", []labels.LabelsDetector{detector}, time.Hour)
	sub := processor.Subscribe("sub-1")
	defer sub.Unsubscribe()

	startLabelsProcessor(t, processor)
	defer stopLabelsProcessor(t, processor)

	first := waitForLabel(t, sub.Events, 200*time.Millisecond)
	second := waitForLabel(t, sub.Events, 200*time.Millisecond)

	got := map[string]string{
		first.A:  first.B,
		second.A: second.B,
	}

	assert.Equal(t, "1.18.23", got["client_version"])
	assert.Equal(t, "solana", got["client_type"])
	detector.AssertExpectations(t)
}

func TestGenericLabelsProcessorPublishesLabelsFromMultipleDetectors(t *testing.T) {
	firstDetector := mocks.NewLabelsDetectorMock()
	firstDetector.On("DetectLabels", mock.Anything).Return(map[string]string{
		"client_version": "1.18.23",
	}).Once()

	secondDetector := mocks.NewLabelsDetectorMock()
	secondDetector.On("DetectLabels", mock.Anything).Return(map[string]string{
		"client_type": "solana",
	}).Once()

	processor := labels.NewGenericLabelsProcessor(
		context.Background(),
		"up-1",
		[]labels.LabelsDetector{firstDetector, secondDetector},
		time.Hour,
	)
	sub := processor.Subscribe("sub-1")
	defer sub.Unsubscribe()

	startLabelsProcessor(t, processor)
	defer stopLabelsProcessor(t, processor)

	first := waitForLabel(t, sub.Events, 200*time.Millisecond)
	second := waitForLabel(t, sub.Events, 200*time.Millisecond)

	got := map[string]string{
		first.A:  first.B,
		second.A: second.B,
	}

	assert.Equal(t, "1.18.23", got["client_version"])
	assert.Equal(t, "solana", got["client_type"])
	firstDetector.AssertExpectations(t)
	secondDetector.AssertExpectations(t)
}

func TestGenericLabelsProcessorPollsDetectorAgainAfterDelay(t *testing.T) {
	detector := mocks.NewLabelsDetectorMock()
	detector.On("DetectLabels", mock.Anything).Return(map[string]string{
		"client_version": "1.18.23",
	}).Once()
	detector.On("DetectLabels", mock.Anything).Return(map[string]string{
		"client_version": "1.18.24",
	}).Once()
	detector.On("DetectLabels", mock.Anything).Return(map[string]string(nil)).Maybe()

	processor := labels.NewGenericLabelsProcessor(context.Background(), "up-1", []labels.LabelsDetector{detector}, 20*time.Millisecond)
	sub := processor.Subscribe("sub-1")
	defer sub.Unsubscribe()

	startLabelsProcessor(t, processor)
	defer stopLabelsProcessor(t, processor)

	first := waitForLabel(t, sub.Events, 200*time.Millisecond)
	second := waitForLabel(t, sub.Events, 200*time.Millisecond)

	assert.Equal(t, lo.T2("client_version", "1.18.23"), first)
	assert.Equal(t, lo.T2("client_version", "1.18.24"), second)
	detector.AssertExpectations(t)
}

func TestGenericLabelsProcessorSkipsEmptyKeysAndValues(t *testing.T) {
	detector := mocks.NewLabelsDetectorMock()
	detector.On("DetectLabels", mock.Anything).Return(map[string]string{
		"":               "ignored",
		"client_type":    "",
		"client_version": "1.18.23",
	}).Once()

	processor := labels.NewGenericLabelsProcessor(context.Background(), "up-1", []labels.LabelsDetector{detector}, time.Hour)
	sub := processor.Subscribe("sub-1")
	defer sub.Unsubscribe()

	startLabelsProcessor(t, processor)
	defer stopLabelsProcessor(t, processor)

	label := waitForLabel(t, sub.Events, 200*time.Millisecond)

	assert.Equal(t, lo.T2("client_version", "1.18.23"), label)
	assertNoLabel(t, sub.Events, 50*time.Millisecond)
	detector.AssertExpectations(t)
}

func TestGenericLabelsProcessorStopCancelsDetection(t *testing.T) {
	cancelled := make(chan struct{})
	detector := mocks.NewLabelsDetectorMock()
	detector.On("DetectLabels", mock.Anything).Run(func(args mock.Arguments) {
		// an in-flight probe: it ends only when the run it belongs to does
		<-args.Get(0).(context.Context).Done()
		close(cancelled)
	}).Return(map[string]string{"archive": "false"}).Once()

	processor := labels.NewGenericLabelsProcessor(context.Background(), "up-1", []labels.LabelsDetector{detector}, time.Hour)
	startLabelsProcessor(t, processor)
	stopLabelsProcessor(t, processor)

	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("Stop did not cancel the in-flight label detection")
	}
	detector.AssertExpectations(t)
}

func TestGenericLabelsProcessorDetectOnceCollectsFromEveryDetector(t *testing.T) {
	clientDetector := mocks.NewLabelsDetectorMock()
	clientDetector.On("DetectLabels", mock.Anything).Return(map[string]string{"client_type": "geth"}).Once()
	archiveDetector := mocks.NewLabelsDetectorMock()
	archiveDetector.On("DetectLabels", mock.Anything).Return(map[string]string{"archive": "true"}).Once()
	processor := labels.NewGenericLabelsProcessor(
		context.Background(), "up-1", []labels.LabelsDetector{clientDetector, archiveDetector}, time.Hour,
	)

	detected := processor.DetectOnce(context.Background())

	assert.ElementsMatch(t, []lo.Tuple2[string, string]{lo.T2("client_type", "geth"), lo.T2("archive", "true")}, detected)
	assert.False(t, processor.Running(), "a one-shot detection starts nothing")
	clientDetector.AssertExpectations(t)
	archiveDetector.AssertExpectations(t)
}

func TestGenericLabelsProcessorDetectOnceSkipsEmptyPairsAndFailedDetectors(t *testing.T) {
	emptyPairs := mocks.NewLabelsDetectorMock()
	emptyPairs.On("DetectLabels", mock.Anything).Return(map[string]string{"": "x", "k": ""}).Once()
	failed := mocks.NewLabelsDetectorMock()
	failed.On("DetectLabels", mock.Anything).Return(nil).Once()
	processor := labels.NewGenericLabelsProcessor(
		context.Background(), "up-1", []labels.LabelsDetector{emptyPairs, failed}, time.Hour,
	)

	assert.Empty(t, processor.DetectOnce(context.Background()))
}

// A detector that maps a failed request to a label would report the cancellation as one.
func TestGenericLabelsProcessorDetectOnceReturnsNothingOnACancelledContext(t *testing.T) {
	detector := mocks.NewLabelsDetectorMock()
	detector.On("DetectLabels", mock.Anything).Return(map[string]string{"client_type": "geth"}).Maybe()
	processor := labels.NewGenericLabelsProcessor(context.Background(), "up-1", []labels.LabelsDetector{detector}, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	assert.Empty(t, processor.DetectOnce(ctx))
}

// resettableLabelsDetector is a detector that counts how often it was told to forget.
type resettableLabelsDetector struct {
	*mocks.LabelsDetectorMock
	resets int
}

func (r *resettableLabelsDetector) Reset() {
	r.resets++
}

func TestGenericLabelsProcessorResetReachesItsDetectors(t *testing.T) {
	resettable := &resettableLabelsDetector{LabelsDetectorMock: mocks.NewLabelsDetectorMock()}
	plain := mocks.NewLabelsDetectorMock()
	processor := labels.NewGenericLabelsProcessor(
		context.Background(), "up-1", []labels.LabelsDetector{resettable, plain}, time.Hour,
	)

	processor.Reset()

	assert.Equal(t, 1, resettable.resets)
	plain.AssertExpectations(t)
}
