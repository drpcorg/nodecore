package lower_bounds_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams/lower_bounds"
	"github.com/drpcorg/nodecore/pkg/test_utils/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type fakeHead struct {
	block atomic.Pointer[protocol.Block]
}

func newFakeHead(height, slot uint64) *fakeHead {
	h := &fakeHead{}
	h.block.Store(&protocol.Block{Height: height, Slot: slot})
	return h
}

func (h *fakeHead) GetCurrentBlock() protocol.Block {
	return *h.block.Load()
}

// withDetection builds the manual bounds on a detected processor with a 1ms initial delay.
func withDetection(manual map[protocol.LowerBoundType]lower_bounds.ManualBound, head lower_bounds.HeadSource) *lower_bounds.GenericLowerBoundProcessor {
	epoch := mocks.NewLowerBoundDetectorMock()
	epoch.On("SupportedTypes").Return([]protocol.LowerBoundType{protocol.EpochBound})
	epoch.On("DetectLowerBound", mock.Anything, mock.Anything).Return([]protocol.LowerBoundData(nil), nil).Maybe()
	epoch.On("Period").Return(time.Hour).Maybe()
	ctx := context.Background()
	detected := lower_bounds.NewGenericLowerBoundProcessorWithDelay(ctx, "up-1", 0, time.Millisecond, []lower_bounds.LowerBoundDetector{epoch})
	return lower_bounds.WithManualBounds(ctx, "up-1", manual, detected, head)
}

func TestFixedBoundDetectorReportsItsValueNow(t *testing.T) {
	detector := lower_bounds.NewFixedBoundDetector(protocol.StateBound, 5_000)

	bounds, err := detector.DetectLowerBound(context.Background(), nil)

	require.NoError(t, err)
	require.Len(t, bounds, 1)
	assert.Equal(t, int64(5_000), bounds[0].Bound)
	assert.Equal(t, protocol.StateBound, bounds[0].Type)
	assert.Equal(t, protocol.LowerBoundFixed, bounds[0].Kind)
	// a fresh timestamp on every run is what flattens the predictions
	assert.InDelta(t, time.Now().Unix(), bounds[0].Timestamp, 1)
	assert.Equal(t, []protocol.LowerBoundType{protocol.StateBound}, detector.SupportedTypes())
}

func TestHeadBoundDetector(t *testing.T) {
	tests := []struct {
		name      string
		boundType protocol.LowerBoundType
		offset    int64
		height    uint64
		slot      uint64
		want      []int64
	}{
		{name: "head minus window", boundType: protocol.BlockBound, offset: -10_064, height: 20_000, want: []int64{9_936}},
		{name: "window wider than the chain", boundType: protocol.BlockBound, offset: -10_064, height: 5_000, want: []int64{1}},
		{name: "slot bound reads the head slot", boundType: protocol.SlotBound, offset: -100, height: 50, slot: 1_000, want: []int64{900}},
		{name: "unknown head", boundType: protocol.BlockBound, offset: -10_064, height: 0, want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			detector := lower_bounds.NewHeadBoundDetector(tt.boundType, tt.offset, newFakeHead(tt.height, tt.slot))

			bounds, err := detector.DetectLowerBound(context.Background(), nil)

			require.NoError(t, err)
			got := make([]int64, 0, len(bounds))
			for _, bound := range bounds {
				assert.Equal(t, tt.boundType, bound.Type)
				assert.Equal(t, protocol.LowerBoundHead, bound.Kind)
				got = append(got, bound.Bound)
			}
			if tt.want == nil {
				assert.Empty(t, got)
			} else {
				assert.Equal(t, tt.want, got)
			}
			assert.Equal(t, []protocol.LowerBoundType{tt.boundType}, detector.SupportedTypes())
		})
	}
}

func TestWithManualBoundsPublishesHeadBoundOnceHeadIsKnown(t *testing.T) {
	processor := withDetection(map[protocol.LowerBoundType]lower_bounds.ManualBound{
		protocol.BlockBound: {Value: -10_064, Head: true},
	}, newFakeHead(20_000, 0))
	sub := processor.Subscribe("sub-1")
	defer sub.Unsubscribe()
	done := startService(t, processor)
	defer stopService(t, processor, done)

	event := waitForLowerBound(t, sub.Events, time.Second)
	assert.Equal(t, protocol.BlockBound, event.Type)
	assert.Equal(t, int64(9_936), event.Bound)
	assert.Equal(t, int64(9_936), processor.PredictLowerBound(protocol.BlockBound, 0))
}

func TestWithManualBoundsWithoutHeadSkipsHeadBounds(t *testing.T) {
	processor := withDetection(map[protocol.LowerBoundType]lower_bounds.ManualBound{
		protocol.BlockBound: {Value: -10_064, Head: true},
		protocol.StateBound: {Value: 7},
	}, nil)
	sub := processor.Subscribe("sub-1")
	defer sub.Unsubscribe()
	done := startService(t, processor)
	defer stopService(t, processor, done)

	event := waitForLowerBound(t, sub.Events, time.Second)
	assert.Equal(t, protocol.StateBound, event.Type)
	assert.Equal(t, int64(7), event.Bound)
	assertNoLowerBound(t, sub.Events, 100*time.Millisecond)
	assert.Equal(t, int64(0), processor.PredictLowerBound(protocol.BlockBound, 0))
}
