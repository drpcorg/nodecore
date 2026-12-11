package upstreams

import "github.com/drpcorg/nodecore/internal/protocol"

// The handlers of the state events that need no memory: what they do depends only on the
// state and the event.

// headChanged stores the new head. A head is always a change, a repeated one included, and
// it is announced with its own event type.
func headChanged(state protocol.UpstreamState, event *protocol.HeadUpstreamStateEvent) stateChange {
	state.HeadData = event.HeadData

	change := stateChanged(state)
	change.publish = &protocol.HeadUpstreamEvent{Status: state.Status, Head: state.HeadData}
	return change
}

func blockChanged(state protocol.UpstreamState, event *protocol.BlockUpstreamStateEvent) stateChange {
	if state.BlockInfo.GetBlock(event.BlockType).Equals(event.Block) {
		return stateUnchanged(state)
	}
	copyBlockInfo := state.BlockInfo.Copy()
	copyBlockInfo.AddBlock(event.Block, event.BlockType)

	state.BlockInfo = copyBlockInfo
	return stateChanged(state)
}

func labelsChanged(state protocol.UpstreamState, event *protocol.LabelsUpstreamStateEvent) stateChange {
	if label, ok := state.Labels.GetLabel(event.Labels.A); ok && label == event.Labels.B {
		return stateUnchanged(state)
	}
	copyLabels := state.Labels.Copy()
	copyLabels.AddLabel(event.Labels.A, event.Labels.B)

	state.Labels = copyLabels
	return stateChanged(state)
}

// capsChanged replaces the capability set wholesale: the event carries the full set.
func capsChanged(state protocol.UpstreamState, event *protocol.CapsUpstreamStateEvent) stateChange {
	if state.Caps != nil && event.Caps != nil && state.Caps.Equal(event.Caps) {
		return stateUnchanged(state)
	}
	state.Caps = event.Caps.Clone()
	return stateChanged(state)
}

func lowerBoundChanged(state protocol.UpstreamState, event *protocol.LowerBoundUpstreamStateEvent) stateChange {
	if !acceptableLowerBound(state, event.Data) {
		return stateUnchanged(state)
	}
	copyLowerBoundInfo := state.LowerBoundsInfo.Copy()
	copyLowerBoundInfo.AddLowerBound(event.Data)

	state.LowerBoundsInfo = copyLowerBoundInfo
	return stateChanged(state)
}

// acceptableLowerBound says whether a bound may be stored: not a repeat, nor one above the upstream head.
// The lower-bound processor decides which bounds replace which; only a live correction comes here
// directly (upstreams without a processor), and it only raises.
func acceptableLowerBound(state protocol.UpstreamState, data protocol.LowerBoundData) bool {
	if head := state.HeadData.Height; data.Type != protocol.SlotBound && head > 0 && data.Bound > int64(head) {
		return false
	}
	lowerBound, ok := state.LowerBoundsInfo.GetLowerBound(data.Type)
	if !ok {
		return true
	}
	if lowerBound == data {
		return false
	}
	if data.Kind == protocol.LowerBoundLive {
		return data.Bound > lowerBound.Bound
	}
	return true
}
