package upstreams

import "github.com/drpcorg/nodecore/internal/protocol"

// availabilityRule derives the published status from what the health probes say and how
// far the upstream's head is behind the chain's.
type availabilityRule struct {
	// syncingLag is the chain's threshold; 0 turns the lag part of the rule off
	syncingLag int64

	// initialStatus is what the probes are taken to say before their first verdict
	initialStatus protocol.AvailabilityStatus

	// probeStatus is the last verdict of the health probes. It is kept apart from the
	// published status because only the derived one is of interest to consumers.
	probeStatus protocol.AvailabilityStatus
	headLag     int64
}

func newAvailabilityRule(initialStatus protocol.AvailabilityStatus, syncingLag int64) *availabilityRule {
	return &availabilityRule{
		syncingLag:    syncingLag,
		initialStatus: initialStatus,
		probeStatus:   initialStatus,
	}
}

// Reset forgets the last verdict and the head lag: the rule is back to what it was before
// the probes said anything.
func (a *availabilityRule) Reset() {
	a.probeStatus = a.initialStatus
	a.headLag = 0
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
