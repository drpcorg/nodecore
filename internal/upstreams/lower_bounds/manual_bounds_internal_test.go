package lower_bounds

import (
	"context"
	"testing"
	"time"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWithManualBoundsWithoutDetectedProcessor(t *testing.T) {
	processor := WithManualBounds(context.Background(), "up-1", map[protocol.LowerBoundType]ManualBound{protocol.StateBound: {Value: 5}}, nil, nil)
	require.NotNil(t, processor)
	// skip the 15s initial delay
	processor.initialDelay = time.Millisecond
	sub := processor.Subscribe("sub-1")
	defer sub.Unsubscribe()
	processor.Start()
	defer processor.Stop()

	select {
	case event := <-sub.Events:
		assert.Equal(t, protocol.StateBound, event.Type)
		assert.Equal(t, int64(5), event.Bound)
		assert.Equal(t, protocol.LowerBoundFixed, event.Kind)
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for the configured bound")
	}
	assert.Equal(t, int64(5), processor.PredictLowerBound(protocol.StateBound, 0))
}

// A live correction from a failed request must not replace a configured bound.
func TestWithManualBoundsIgnoresLiveBoundOfConfiguredType(t *testing.T) {
	processor := WithManualBounds(context.Background(), "up-1", map[protocol.LowerBoundType]ManualBound{protocol.StateBound: {Value: 100}}, nil, nil)
	sub := processor.Subscribe("sub-1")
	defer sub.Unsubscribe()

	state := protocol.NewLowerBoundDataNow(500, protocol.StateBound)
	state.Kind = protocol.LowerBoundLive
	trace := protocol.NewLowerBoundDataNow(500, protocol.TraceBound)
	trace.Kind = protocol.LowerBoundLive
	processor.UpdateLiveBound(state)
	processor.UpdateLiveBound(trace)

	assert.Equal(t, trace, <-sub.Events, "a type that is not configured takes the live bound")
	assert.Empty(t, sub.Events)
	_, stored := processor.lowerBounds.GetLastBound(protocol.StateBound)
	assert.False(t, stored)
}

type resetCountingDetector struct {
	FixedBoundDetector
	resets int
}

func (r *resetCountingDetector) Reset() {
	r.resets++
}

func TestTypeFilterForwardsReset(t *testing.T) {
	wrapped := &resetCountingDetector{}
	filter := &typeFilter{LowerBoundDetector: wrapped, types: []protocol.LowerBoundType{protocol.StateBound}}

	filter.Reset()

	assert.Equal(t, 1, wrapped.resets)
}

func TestTypeFilterResetToleratesADetectorWithoutMemory(t *testing.T) {
	filter := &typeFilter{LowerBoundDetector: NewFixedBoundDetector(protocol.StateBound, 5)}

	assert.NotPanics(t, filter.Reset)
}
