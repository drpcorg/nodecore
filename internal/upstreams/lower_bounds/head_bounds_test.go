package lower_bounds_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams/lower_bounds"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeHead struct {
	block atomic.Pointer[protocol.Block]
}

func newFakeHead(height, slot uint64) *fakeHead {
	h := &fakeHead{}
	h.set(height, slot)
	return h
}

func (h *fakeHead) set(height, slot uint64) {
	h.block.Store(&protocol.Block{Height: height, Slot: slot})
}

func (h *fakeHead) GetCurrentBlock() protocol.Block {
	return *h.block.Load()
}

func headProcessor(manual map[protocol.LowerBoundType]lower_bounds.ManualBound, head lower_bounds.HeadSource) *lower_bounds.GenericLowerBoundProcessor {
	processor := lower_bounds.WithManualBounds(context.Background(), "up-1", manual, nil, head)
	return processor.WithHeadInterval(20 * time.Millisecond)
}

// waitForBound skips re-emits of other values until want arrives.
func waitForBound(t *testing.T, ch <-chan protocol.LowerBoundData, boundType protocol.LowerBoundType, want int64) {
	t.Helper()
	deadline := time.After(time.Second)
	for {
		select {
		case event := <-ch:
			if event.Type == boundType && event.Bound == want {
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s bound %d", boundType, want)
		}
	}
}

func TestHeadBoundWaitsForHeadThenFollowsIt(t *testing.T) {
	head := newFakeHead(0, 0)
	processor := headProcessor(map[protocol.LowerBoundType]lower_bounds.ManualBound{
		protocol.BlockBound: {Value: -10064, Head: true},
		protocol.StateBound: {Value: 7},
	}, head)
	sub := processor.Subscribe("sub-1")
	defer sub.Unsubscribe()
	done := startService(t, processor)
	defer stopService(t, processor, done)

	fixed := waitForLowerBound(t, sub.Events, time.Second)
	assert.Equal(t, int64(7), fixed.Bound)
	assert.Equal(t, protocol.StateBound, fixed.Type)
	// an unknown head publishes nothing, and nothing is claimed
	assertNoLowerBound(t, sub.Events, 100*time.Millisecond)
	assert.Equal(t, int64(0), processor.PredictLowerBound(protocol.BlockBound, 0))

	head.set(20_000, 0)
	waitForBound(t, sub.Events, protocol.BlockBound, 9_936)
	head.set(20_010, 0)
	waitForBound(t, sub.Events, protocol.BlockBound, 9_946)

	// prediction reads the live head before the next publish
	head.set(20_100, 0)
	assert.Equal(t, int64(10_036), processor.PredictLowerBound(protocol.BlockBound, 0))
	assert.Equal(t, int64(7), processor.PredictLowerBound(protocol.StateBound, 1000))
}

func TestHeadBoundNeverMovesBackAndClampsToOne(t *testing.T) {
	head := newFakeHead(5_000, 0)
	processor := headProcessor(map[protocol.LowerBoundType]lower_bounds.ManualBound{
		protocol.BlockBound: {Value: -10064, Head: true},
	}, head)
	sub := processor.Subscribe("sub-1")
	defer sub.Unsubscribe()
	done := startService(t, processor)
	defer stopService(t, processor, done)

	// a window wider than the chain covers it from block 1
	waitForBound(t, sub.Events, protocol.BlockBound, 1)

	head.set(30_000, 0)
	waitForBound(t, sub.Events, protocol.BlockBound, 19_936)

	// a head that steps back (reorg, other node) must not lower the bound
	head.set(29_990, 0)
	deadline := time.After(150 * time.Millisecond)
	for {
		select {
		case event := <-sub.Events:
			require.GreaterOrEqual(t, event.Bound, int64(19_936))
		case <-deadline:
			return
		}
	}
}

func TestHeadBoundOfSlotsUsesHeadSlot(t *testing.T) {
	head := newFakeHead(50, 1_000)
	processor := headProcessor(map[protocol.LowerBoundType]lower_bounds.ManualBound{
		protocol.SlotBound: {Value: -100, Head: true},
	}, head)
	sub := processor.Subscribe("sub-1")
	defer sub.Unsubscribe()
	done := startService(t, processor)
	defer stopService(t, processor, done)

	waitForBound(t, sub.Events, protocol.SlotBound, 900)
}

func TestHeadBoundWithoutHeadPublishesNothing(t *testing.T) {
	processor := headProcessor(map[protocol.LowerBoundType]lower_bounds.ManualBound{
		protocol.BlockBound: {Value: -10064, Head: true},
	}, nil)
	sub := processor.Subscribe("sub-1")
	defer sub.Unsubscribe()
	done := startService(t, processor)
	defer stopService(t, processor, done)

	assertNoLowerBound(t, sub.Events, 100*time.Millisecond)
	assert.Equal(t, int64(0), processor.PredictLowerBound(protocol.BlockBound, 0))
}
