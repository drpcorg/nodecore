package lower_bounds

import (
	"context"
	"testing"
	"time"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/stretchr/testify/assert"
)

// A detection stored before a live bound arrived must not be published after it.
func TestPublishIfCurrentSkipsDetectionReplacedByLiveBound(t *testing.T) {
	processor := newGenericLowerBoundProcessor(context.Background(), "up-1", 0, time.Millisecond, nil)
	sub := processor.Subscribe(t.Name())
	defer sub.Unsubscribe()

	detected := protocol.NewLowerBoundData(1000, 100, protocol.StateBound)
	processor.lowerBounds.UpdateBound(detected)
	live := protocol.NewLowerBoundData(5000, 101, protocol.StateBound)
	live.Kind = protocol.LowerBoundLive
	processor.UpdateLiveBound(live)
	processor.publishIfCurrent(detected)

	assert.Equal(t, live, <-sub.Events)
	assert.Empty(t, sub.Events)
}

type retestingFixed struct {
	*FixedBoundDetector
	current int64
}

func (d *retestingFixed) RetestedType() protocol.LowerBoundType { return protocol.StateBound }

func (d *retestingFixed) SetCurrentBound(bound int64) { d.current = bound }

func TestTypeFilterRetestsOnlyKeptType(t *testing.T) {
	inner := &retestingFixed{FixedBoundDetector: NewFixedBoundDetector(protocol.StateBound, 10)}
	kept := &typeFilter{LowerBoundDetector: inner, types: []protocol.LowerBoundType{protocol.StateBound}}
	assert.Equal(t, protocol.StateBound, kept.RetestedType())
	kept.SetCurrentBound(42)
	assert.Equal(t, int64(42), inner.current)

	configured := &typeFilter{LowerBoundDetector: inner, types: []protocol.LowerBoundType{protocol.TraceBound}}
	assert.Equal(t, protocol.UnknownBound, configured.RetestedType(), "the retested type is configured by hand")
}
