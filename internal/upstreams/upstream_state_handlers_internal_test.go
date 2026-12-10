package upstreams

import (
	"testing"

	mapset "github.com/deckarep/golang-set/v2"
	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLowerBoundChanged(t *testing.T) {
	state := testUpstreamState()
	event := &protocol.LowerBoundUpstreamStateEvent{
		Data: protocol.NewLowerBoundData(42, 100, protocol.BlockBound),
	}

	change := lowerBoundChanged(state, event)
	bound, ok := change.state.LowerBoundsInfo.GetLowerBound(protocol.BlockBound)
	_, originalHasBound := state.LowerBoundsInfo.GetLowerBound(protocol.BlockBound)

	assert.True(t, change.changed)
	assert.False(t, originalHasBound)
	assert.True(t, ok)
	assert.Equal(t, event.Data, bound)
	assert.NotSame(t, state.LowerBoundsInfo, change.state.LowerBoundsInfo)
	assert.False(t, lowerBoundChanged(change.state, event).changed)
}

// A lower republish and a bound above the head are ignored; only the archive reset (1) may
// lower a bound.
func TestLowerBoundChangedNeverLowersExceptArchiveReset(t *testing.T) {
	apply := func(state protocol.UpstreamState, data protocol.LowerBoundData) protocol.UpstreamState {
		return lowerBoundChanged(state, &protocol.LowerBoundUpstreamStateEvent{Data: data}).state
	}
	boundOf := func(state protocol.UpstreamState, tp protocol.LowerBoundType) int64 {
		bound, _ := state.LowerBoundsInfo.GetLowerBound(tp)
		return bound.Bound
	}
	state := testUpstreamState()
	state.HeadData = protocol.NewBlockWithHeight(93637984)
	state = apply(state, protocol.NewLowerBoundData(93637370, 100, protocol.StateBound))
	assert.Equal(t, int64(93637370), boundOf(state, protocol.StateBound))

	state = apply(state, protocol.NewLowerBoundData(93569024, 101, protocol.StateBound))
	assert.Equal(t, int64(93637370), boundOf(state, protocol.StateBound), "lower republish is ignored")

	state = apply(state, protocol.NewLowerBoundData(93637400, 102, protocol.StateBound))
	assert.Equal(t, int64(93637400), boundOf(state, protocol.StateBound), "higher bound is accepted")

	state = apply(state, protocol.NewLowerBoundData(93637985, 103, protocol.StateBound))
	assert.Equal(t, int64(93637400), boundOf(state, protocol.StateBound), "bound above head is ignored")

	state = apply(state, protocol.NewLowerBoundData(93637984, 104, protocol.StateBound))
	assert.Equal(t, int64(93637984), boundOf(state, protocol.StateBound), "bound equal to head is accepted")

	state = apply(state, protocol.NewLowerBoundData(1, 105, protocol.StateBound))
	assert.Equal(t, int64(1), boundOf(state, protocol.StateBound), "archive reset is accepted")

	state = apply(state, protocol.NewLowerBoundData(5, 106, protocol.BlockBound))
	assert.Equal(t, int64(5), boundOf(state, protocol.BlockBound), "other types are independent")

	noHead := testUpstreamState()
	noHead = apply(noHead, protocol.NewLowerBoundData(42, 107, protocol.StateBound))
	assert.Equal(t, int64(42), boundOf(noHead, protocol.StateBound), "unknown head (0) does not block updates")
}

func TestBlockChanged(t *testing.T) {
	state := testUpstreamState()
	block := protocol.NewBlockWithHeights(10, 20)
	event := &protocol.BlockUpstreamStateEvent{
		Block:     block,
		BlockType: protocol.FinalizedBlock,
	}

	change := blockChanged(state, event)

	assert.True(t, change.changed)
	assert.True(t, protocol.Block{}.Equals(state.BlockInfo.GetBlock(protocol.FinalizedBlock)))
	assert.True(t, block.Equals(change.state.BlockInfo.GetBlock(protocol.FinalizedBlock)))
	assert.NotSame(t, state.BlockInfo, change.state.BlockInfo)
	assert.False(t, blockChanged(change.state, event).changed)
}

func TestLabelsChanged(t *testing.T) {
	state := testUpstreamState()
	event := &protocol.LabelsUpstreamStateEvent{
		Labels: lo.T2("region", "us-east-1"),
	}

	change := labelsChanged(state, event)
	label, ok := change.state.Labels.GetLabel("region")
	_, originalHasLabel := state.Labels.GetLabel("region")

	assert.True(t, change.changed)
	assert.False(t, originalHasLabel)
	assert.True(t, ok)
	assert.Equal(t, "us-east-1", label)
	assert.NotSame(t, state.Labels, change.state.Labels)
	assert.False(t, labelsChanged(change.state, event).changed)
}

func TestCapsChanged(t *testing.T) {
	stateWithCaps := func(caps ...protocol.Cap) protocol.UpstreamState {
		return protocol.DefaultUpstreamState(nil, mapset.NewThreadUnsafeSet(caps...), "u", nil, nil)
	}

	t.Run("replaces the cap set wholesale", func(t *testing.T) {
		state := stateWithCaps(protocol.WsCap, protocol.PendingTxCap)
		event := &protocol.CapsUpstreamStateEvent{
			Caps: mapset.NewThreadUnsafeSet[protocol.Cap](protocol.WsCap, protocol.NewHeadsCap),
		}

		change := capsChanged(state, event)

		assert.True(t, change.changed)
		assert.True(t, change.state.Caps.Contains(protocol.WsCap))
		assert.True(t, change.state.Caps.Contains(protocol.NewHeadsCap))
		// PendingTxCap was in the old set but not the new one -> dropped.
		assert.False(t, change.state.Caps.Contains(protocol.PendingTxCap))
		// the state gets a clone, mutating the event's set must not touch upstream state
		assert.NotSame(t, event.Caps, change.state.Caps)
	})

	t.Run("empty caps clears everything", func(t *testing.T) {
		state := stateWithCaps(protocol.WsCap, protocol.NewHeadsCap, protocol.LogsCap, protocol.PendingTxCap)
		event := &protocol.CapsUpstreamStateEvent{Caps: mapset.NewThreadUnsafeSet[protocol.Cap]()}

		change := capsChanged(state, event)

		assert.True(t, change.changed)
		assert.Equal(t, 0, change.state.Caps.Cardinality())
	})

	t.Run("ignored only for an equal set", func(t *testing.T) {
		state := stateWithCaps(protocol.WsCap, protocol.PendingTxCap)

		same := &protocol.CapsUpstreamStateEvent{
			Caps: mapset.NewThreadUnsafeSet[protocol.Cap](protocol.WsCap, protocol.PendingTxCap),
		}
		different := &protocol.CapsUpstreamStateEvent{
			Caps: mapset.NewThreadUnsafeSet[protocol.Cap](protocol.WsCap),
		}

		assert.False(t, capsChanged(state, same).changed)
		assert.True(t, capsChanged(state, different).changed)
	})
}

func TestHeadChangedAlwaysChangesAndAnnouncesAHeadEvent(t *testing.T) {
	state := testUpstreamState()
	head := protocol.NewBlockWithHeight(123)

	first := headChanged(state, &protocol.HeadUpstreamStateEvent{HeadData: head})
	repeated := headChanged(first.state, &protocol.HeadUpstreamStateEvent{HeadData: head})

	assert.True(t, protocol.ZeroBlock{}.Equals(state.HeadData))
	for _, change := range []stateChange{first, repeated} {
		assert.True(t, change.changed, "a head is always a change, a repeated one included")
		assert.Equal(t, head, change.state.HeadData)
		headEvent, ok := change.publish.(*protocol.HeadUpstreamEvent)
		require.True(t, ok)
		assert.Equal(t, state.Status, headEvent.Status)
		assert.True(t, head.Equals(headEvent.Head))
	}
}

func TestHandlersWithoutMemoryAskForNothingLater(t *testing.T) {
	state := testUpstreamState()
	changes := []stateChange{
		blockChanged(state, &protocol.BlockUpstreamStateEvent{Block: protocol.NewBlockWithHeight(5), BlockType: protocol.FinalizedBlock}),
		labelsChanged(state, &protocol.LabelsUpstreamStateEvent{Labels: lo.T2("region", "us-east-1")}),
		capsChanged(state, &protocol.CapsUpstreamStateEvent{Caps: mapset.NewThreadUnsafeSet(protocol.WsCap)}),
		lowerBoundChanged(state, &protocol.LowerBoundUpstreamStateEvent{Data: protocol.NewLowerBoundData(42, 100, protocol.BlockBound)}),
	}
	for _, change := range changes {
		assert.True(t, change.changed)
		stateEvent, ok := change.publish.(*protocol.StateUpstreamEvent)
		require.True(t, ok, "only a head has its own event type")
		assert.Equal(t, change.state, *stateEvent.State)
		assert.Empty(t, change.later)
	}
}

// A live bound from a failed request only raises; the next detected bound replaces it, lower or not.
func TestLowerBoundChangedLiveIsProvisional(t *testing.T) {
	apply := func(state protocol.UpstreamState, data protocol.LowerBoundData) protocol.UpstreamState {
		return lowerBoundChanged(state, &protocol.LowerBoundUpstreamStateEvent{Data: data}).state
	}
	boundOf := func(state protocol.UpstreamState) protocol.LowerBoundData {
		bound, _ := state.LowerBoundsInfo.GetLowerBound(protocol.StateBound)
		return bound
	}
	live := func(bound, ts int64) protocol.LowerBoundData {
		data := protocol.NewLowerBoundData(bound, ts, protocol.StateBound)
		data.Kind = protocol.LowerBoundLive
		return data
	}
	state := testUpstreamState()
	state.HeadData = protocol.NewBlockWithHeight(10_000)
	state = apply(state, protocol.NewLowerBoundData(1000, 100, protocol.StateBound))

	state = apply(state, live(900, 101))
	assert.Equal(t, int64(1000), boundOf(state).Bound, "a live bound never lowers")

	state = apply(state, live(5000, 102))
	assert.Equal(t, int64(5000), boundOf(state).Bound, "a live bound raises")

	state = apply(state, live(4000, 103))
	assert.Equal(t, int64(5000), boundOf(state).Bound, "a lower live bound is ignored")

	state = apply(state, protocol.NewLowerBoundData(1000, 104, protocol.StateBound))
	assert.Equal(t, int64(1000), boundOf(state).Bound, "the next detected bound replaces a live one")
	assert.Equal(t, protocol.LowerBoundDetected, boundOf(state).Kind)

	state = apply(state, protocol.NewLowerBoundData(800, 105, protocol.StateBound))
	assert.Equal(t, int64(1000), boundOf(state).Bound, "a lower detected bound is still ignored")
}
