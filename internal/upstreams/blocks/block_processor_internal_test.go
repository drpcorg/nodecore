package blocks

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/stretchr/testify/assert"
)

func TestGenericBlockProcessorStopCancelsInFlightPoll(t *testing.T) {
	specific := newBlockingSpecific()
	// the timeout is far away: only the run's context can end the fetch
	processor := NewGenericBlockProcessor(context.Background(), "up", time.Hour, time.Hour, false, true, &stubConnector{}, specific)

	processor.Start()
	processor.Stop()

	requireCancelled(t, specific, "the in-flight finalized block fetch")
}

// finalizedFuncSpecific is a chain specific whose finalized block fetch is the given function.
type finalizedFuncSpecific struct {
	*blockingSpecific
	finalized func(ctx context.Context) (protocol.Block, error)
}

func (f *finalizedFuncSpecific) GetFinalizedBlock(ctx context.Context) (protocol.Block, error) {
	return f.finalized(ctx)
}

// A run keeps its last blocks to itself, so a loop of the previous run that is still alive
// could take a block meant for the new one and judge it by its own memory. Stop therefore
// returns only when the run's goroutines have ended.
func TestGenericBlockProcessorStopWaitsForItsLoops(t *testing.T) {
	entered := make(chan struct{})
	var ended atomic.Bool
	specific := &finalizedFuncSpecific{blockingSpecific: newBlockingSpecific()}
	specific.finalized = func(ctx context.Context) (protocol.Block, error) {
		close(entered)
		<-ctx.Done()
		time.Sleep(30 * time.Millisecond)
		ended.Store(true)
		return protocol.ZeroBlock{}, ctx.Err()
	}
	processor := NewGenericBlockProcessor(context.Background(), "up", time.Hour, time.Hour, false, true, &stubConnector{}, specific)

	processor.Start()
	<-entered
	processor.Stop()

	assert.True(t, ended.Load(), "Stop returned while a poll of the run was still going")
}

// A poll that gets its block after the stop has nobody to hand it to. It must give up and
// not hold the Stop that waits for it.
func TestGenericBlockProcessorStopIsNotHeldByAPollWithNoReader(t *testing.T) {
	entered := make(chan struct{})
	specific := &finalizedFuncSpecific{blockingSpecific: newBlockingSpecific()}
	var processor *GenericBlockProcessor
	specific.finalized = func(ctx context.Context) (protocol.Block, error) {
		close(entered)
		<-ctx.Done()
		// keep the channel full until the event loop of the stopped run is surely gone
		for deadline := time.Now().Add(30 * time.Millisecond); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			for len(processor.manualBlockChan) < cap(processor.manualBlockChan) {
				processor.manualBlockChan <- &BlockEvent{Block: protocol.NewBlockWithHeight(1), BlockType: protocol.FinalizedBlock}
			}
		}
		return protocol.NewBlockWithHeight(7), nil
	}
	processor = NewGenericBlockProcessor(context.Background(), "up", time.Hour, time.Hour, false, true, &stubConnector{}, specific)

	processor.Start()
	<-entered
	stopped := make(chan struct{})
	go func() {
		processor.Stop()
		close(stopped)
	}()

	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("Stop is held by a poll that cannot hand its block over")
	}
}
