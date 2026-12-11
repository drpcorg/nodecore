package upstreams

import (
	"testing"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAvailabilityRuleProbeVerdictSetsTheStatus(t *testing.T) {
	rule := newAvailabilityRule(protocol.Available, 6)

	down := rule.probeVerdict(testUpstreamState(), &protocol.StatusUpstreamStateEvent{Status: protocol.Unavailable})
	assert.True(t, down.changed)
	assert.Equal(t, protocol.Unavailable, down.state.Status)

	repeated := rule.probeVerdict(down.state, &protocol.StatusUpstreamStateEvent{Status: protocol.Unavailable})
	assert.False(t, repeated.changed)
	assert.Nil(t, repeated.publish, "nothing changed, so there is nothing to tell")
	assert.Empty(t, repeated.later)
}

func TestAvailabilityRuleLagDrivesSyncing(t *testing.T) {
	rule := newAvailabilityRule(protocol.Available, 6)

	atThreshold := rule.lagChanged(testUpstreamState(), &protocol.HeadLagUpstreamStateEvent{Lag: 6})
	assert.False(t, atThreshold.changed, "a lag equal to the threshold is still within it")

	behind := rule.lagChanged(atThreshold.state, &protocol.HeadLagUpstreamStateEvent{Lag: 100})
	assert.True(t, behind.changed)
	assert.Equal(t, protocol.Syncing, behind.state.Status)

	caughtUp := rule.lagChanged(behind.state, &protocol.HeadLagUpstreamStateEvent{Lag: 1})
	assert.True(t, caughtUp.changed)
	assert.Equal(t, protocol.Available, caughtUp.state.Status)
}

func TestAvailabilityRuleLagNeverUpgradesUnavailable(t *testing.T) {
	rule := newAvailabilityRule(protocol.Available, 6)
	down := rule.probeVerdict(testUpstreamState(), &protocol.StatusUpstreamStateEvent{Status: protocol.Unavailable})

	change := rule.lagChanged(down.state, &protocol.HeadLagUpstreamStateEvent{Lag: 1})

	assert.False(t, change.changed)
	assert.Equal(t, protocol.Unavailable, change.state.Status)
}

func TestAvailabilityRuleRemembersTheLagForTheNextVerdict(t *testing.T) {
	rule := newAvailabilityRule(protocol.Available, 6)
	down := rule.probeVerdict(testUpstreamState(), &protocol.StatusUpstreamStateEvent{Status: protocol.Unavailable})
	stillDown := rule.lagChanged(down.state, &protocol.HeadLagUpstreamStateEvent{Lag: 100})

	back := rule.probeVerdict(stillDown.state, &protocol.StatusUpstreamStateEvent{Status: protocol.Available})

	assert.Equal(t, protocol.Syncing, back.state.Status, "the node is healthy again but still 100 blocks behind")
}

func TestAvailabilityRuleZeroThresholdDisablesTheLag(t *testing.T) {
	rule := newAvailabilityRule(protocol.Available, 0)

	change := rule.lagChanged(testUpstreamState(), &protocol.HeadLagUpstreamStateEvent{Lag: 1_000_000})

	assert.False(t, change.changed)
}

func TestAvailabilityRuleIsSyncedUnlessTheProbesSaySyncing(t *testing.T) {
	rule := newAvailabilityRule(protocol.Available, 6)
	assert.Equal(t, syncedCondition, rule.conditions())

	behind := rule.lagChanged(testUpstreamState(), &protocol.HeadLagUpstreamStateEvent{Lag: 100})
	require.Equal(t, protocol.Syncing, behind.state.Status)
	assert.Equal(t, syncedCondition, rule.conditions(), "behind on blocks is not a syncing verdict")

	rule.probeVerdict(testUpstreamState(), &protocol.StatusUpstreamStateEvent{Status: protocol.Syncing})
	assert.Equal(t, needs(), rule.conditions())

	for _, status := range []protocol.AvailabilityStatus{protocol.Unavailable, protocol.Immature, protocol.Available} {
		rule.probeVerdict(testUpstreamState(), &protocol.StatusUpstreamStateEvent{Status: status})
		assert.Equalf(t, syncedCondition, rule.conditions(), "any verdict but syncing counts as synced, %s included", status)
	}
}

func TestAvailabilityRuleWithoutAVerdictIsSynced(t *testing.T) {
	// an upstream built without an initial status has the zero one
	rule := newAvailabilityRule(0, 6)

	assert.Equal(t, syncedCondition, rule.conditions())
}

func TestAvailabilityRuleResetGoesBackToTheInitialVerdict(t *testing.T) {
	rule := newAvailabilityRule(protocol.Unavailable, 6)
	state := testUpstreamState()
	state = rule.probeVerdict(state, &protocol.StatusUpstreamStateEvent{Status: protocol.Available}).state
	state = rule.lagChanged(state, &protocol.HeadLagUpstreamStateEvent{Lag: 10}).state
	require.Equal(t, protocol.Syncing, state.Status)

	rule.Reset()

	assert.Equal(t, protocol.Unavailable, rule.probeStatus)
	assert.Equal(t, int64(0), rule.headLag)
}

func TestAvailabilityRuleResetForgetsASyncingVerdict(t *testing.T) {
	rule := newAvailabilityRule(protocol.Available, 6)
	rule.probeVerdict(testUpstreamState(), &protocol.StatusUpstreamStateEvent{Status: protocol.Syncing})
	require.Equal(t, needs(), rule.conditions())

	rule.Reset()

	assert.Equal(t, syncedCondition, rule.conditions())
}
