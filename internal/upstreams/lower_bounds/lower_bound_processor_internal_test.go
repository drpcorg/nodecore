package lower_bounds

import (
	"context"
	"testing"
	"time"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
	given protocol.CurrentLowerBounds
}

func (d *retestingFixed) RetestedType() protocol.LowerBoundType { return protocol.StateBound }

func (d *retestingFixed) DetectLowerBound(ctx context.Context, current protocol.CurrentLowerBounds) ([]protocol.LowerBoundData, error) {
	d.given = current
	return d.FixedBoundDetector.DetectLowerBound(ctx, current)
}

// The filter hands the detector the bounds of the types it still reports: a configured one is not its own.
func TestTypeFilterRetestsOnlyKeptType(t *testing.T) {
	inner := &retestingFixed{FixedBoundDetector: NewFixedBoundDetector(protocol.StateBound, 10)}
	state := protocol.NewLowerBoundData(42, 1, protocol.StateBound)
	trace := protocol.NewLowerBoundData(50, 1, protocol.TraceBound)
	current := protocol.CurrentLowerBounds{protocol.StateBound: state, protocol.TraceBound: trace}

	kept := &typeFilter{LowerBoundDetector: inner, types: []protocol.LowerBoundType{protocol.StateBound}}
	assert.Equal(t, protocol.StateBound, kept.RetestedType())
	_, err := kept.DetectLowerBound(context.Background(), current)
	require.NoError(t, err)
	assert.Equal(t, protocol.CurrentLowerBounds{protocol.StateBound: state}, inner.given)

	configured := &typeFilter{LowerBoundDetector: inner, types: []protocol.LowerBoundType{protocol.TraceBound}}
	assert.Equal(t, protocol.UnknownBound, configured.RetestedType(), "the retested type is configured by hand")
	_, err = configured.DetectLowerBound(context.Background(), current)
	require.NoError(t, err)
	assert.Equal(t, protocol.CurrentLowerBounds{protocol.TraceBound: trace}, inner.given)
}
