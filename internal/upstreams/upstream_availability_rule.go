package upstreams

import "github.com/drpcorg/nodecore/internal/protocol"

// availabilityRule derives the published status from what the health probes say and how
// far the upstream's head is behind the chain's.
type availabilityRule struct {
	// syncingLag is the chain's threshold; 0 turns the lag part of the rule off
	syncingLag int64

	// probeStatus is the last verdict of the health probes. It is kept apart from the
	// published status because only the derived one is of interest to consumers.
	probeStatus protocol.AvailabilityStatus
	headLag     int64
}

func newAvailabilityRule(probeStatus protocol.AvailabilityStatus, syncingLag int64) *availabilityRule {
	return &availabilityRule{
		syncingLag:  syncingLag,
		probeStatus: probeStatus,
	}
}

func (a *availabilityRule) probeVerdict(state protocol.UpstreamState, event *protocol.StatusUpstreamStateEvent) stateChange {
	a.probeStatus = event.Status
	return a.derive(state)
}

func (a *availabilityRule) lagChanged(state protocol.UpstreamState, event *protocol.HeadLagUpstreamStateEvent) stateChange {
	a.headLag = event.Lag
	return a.derive(state)
}

// conditions says whether the node is synced as far as the probes know: any verdict but
// Syncing counts, a head lag does not.
func (a *availabilityRule) conditions() runConditions {
	if a.probeStatus == protocol.Syncing {
		return needs()
	}
	return syncedCondition
}

func (a *availabilityRule) derive(state protocol.UpstreamState) stateChange {
	status := protocol.StatusByLag(a.headLag, a.probeStatus, a.syncingLag)
	if status == state.Status {
		return stateUnchanged(state)
	}
	state.Status = status
	return stateChanged(state)
}
