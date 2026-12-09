package blocks_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams/blocks"
	"github.com/drpcorg/nodecore/pkg/test_utils/mocks"
	"github.com/drpcorg/nodecore/pkg/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// What a block processor remembers about the node lives inside one run: a restarted
// processor starts over. It runs only while its upstream is admitted, so a restart is a
// node that came back, possibly re-synced or replaced.

// newManualBlockProcessor is a block processor that polls nothing: it only handles the
// blocks handed to UpdateBlock.
func newManualBlockProcessor() *blocks.GenericBlockProcessor {
	return blocks.NewGenericBlockProcessor(
		context.Background(), "1", time.Hour, time.Second, true, true,
		mocks.NewConnectorMock(), &blockProcessorChainSpecificNoSafeStub{},
	)
}

func waitForBlock(t *testing.T, sub *utils.Subscription[blocks.BlockEvent]) blocks.BlockEvent {
	t.Helper()

	select {
	case event := <-sub.Events:
		return event
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for a block event")
		return blocks.BlockEvent{}
	}
}

func assertNoBlock(t *testing.T, sub *utils.Subscription[blocks.BlockEvent]) {
	t.Helper()

	select {
	case event := <-sub.Events:
		t.Fatalf("unexpected block event: %+v", event)
	case <-time.After(60 * time.Millisecond):
	}
}

func TestGenericBlockProcessorRejectsALowerBlockWithinARun(t *testing.T) {
	processor := newManualBlockProcessor()
	sub := processor.Subscribe("sub")
	defer sub.Unsubscribe()
	processor.Start()
	defer processor.Stop()

	processor.UpdateBlock(protocol.NewBlockWithHeight(100), protocol.FinalizedBlock)
	require.Equal(t, uint64(100), waitForBlock(t, sub).Block.Height)

	processor.UpdateBlock(protocol.NewBlockWithHeight(50), protocol.FinalizedBlock)
	assertNoBlock(t, sub)
}

func TestGenericBlockProcessorAcceptsALowerBlockAfterARestart(t *testing.T) {
	processor := newManualBlockProcessor()
	sub := processor.Subscribe("sub")
	defer sub.Unsubscribe()

	processor.Start()
	processor.UpdateBlock(protocol.NewBlockWithHeight(100), protocol.FinalizedBlock)
	require.Equal(t, uint64(100), waitForBlock(t, sub).Block.Height)
	processor.Stop()

	processor.Start()
	defer processor.Stop()
	processor.UpdateBlock(protocol.NewBlockWithHeight(50), protocol.FinalizedBlock)
	assert.Equal(t, uint64(50), waitForBlock(t, sub).Block.Height)
}

// A block handed over while the processor is stopped waits in its channel. Read first on the
// next start it would pass the height check and then keep the lower blocks of a re-synced
// node out.
func TestGenericBlockProcessorDropsBlocksQueuedWhileStopped(t *testing.T) {
	processor := newManualBlockProcessor()
	sub := processor.Subscribe("sub")
	defer sub.Unsubscribe()
	processor.UpdateBlock(protocol.NewBlockWithHeight(100), protocol.FinalizedBlock)

	processor.Start()
	defer processor.Stop()

	assertNoBlock(t, sub)
}

// unsupportedFinalizedStub answers every finalized poll with an error that says the node
// does not serve the tag.
type unsupportedFinalizedStub struct {
	blockProcessorChainSpecificNoSafeStub
	polls atomic.Int32
}

func (u *unsupportedFinalizedStub) GetFinalizedBlock(context.Context) (protocol.Block, error) {
	u.polls.Add(1)
	return protocol.ZeroBlock{}, protocol.ResponseErrorWithData(1, "block not found", nil)
}

func newUnsupportedFinalizedProcessor(pollInterval time.Duration) (*blocks.GenericBlockProcessor, *unsupportedFinalizedStub) {
	chainSpecific := &unsupportedFinalizedStub{}
	processor := blocks.NewGenericBlockProcessor(
		context.Background(), "1", pollInterval, time.Second, false, true, mocks.NewConnectorMock(), chainSpecific,
	)
	return processor, chainSpecific
}

func TestGenericBlockProcessorStopsPollingAnUnsupportedTagWithinARun(t *testing.T) {
	processor, chainSpecific := newUnsupportedFinalizedProcessor(5 * time.Millisecond)

	processor.Start()
	defer processor.Stop()

	require.Eventually(t, func() bool { return chainSpecific.polls.Load() == 1 }, time.Second, time.Millisecond)
	time.Sleep(60 * time.Millisecond)
	assert.Equal(t, int32(1), chainSpecific.polls.Load())
}

func TestGenericBlockProcessorPollsAnUnsupportedTagAgainAfterARestart(t *testing.T) {
	processor, chainSpecific := newUnsupportedFinalizedProcessor(time.Hour)
	polled := func(times int32) func() bool {
		return func() bool { return chainSpecific.polls.Load() == times }
	}

	processor.Start()
	require.Eventually(t, polled(1), time.Second, time.Millisecond)
	processor.Stop()

	processor.Start()
	defer processor.Stop()
	assert.Eventually(t, polled(2), time.Second, time.Millisecond)
}
