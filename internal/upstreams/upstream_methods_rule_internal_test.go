package upstreams

import (
	"testing"
	"time"

	mapset "github.com/deckarep/golang-set/v2"
	"github.com/drpcorg/nodecore/internal/config"
	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/pkg/test_utils/specs_utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const banDuration = 20 * time.Millisecond

func newTestMethodsRule(t *testing.T, methodsConfig *config.MethodsConfig) *methodsRule {
	t.Helper()
	specs_utils.LoadMethodSpecs()
	return newMethodsRule("id", "eth", methodsConfig, nil)
}

func supports(change stateChange, method string) bool {
	return change.state.UpstreamMethods.GetSupportedMethods().ContainsOne(method)
}

func banEvent(method string) *protocol.BanMethodUpstreamStateEvent {
	return &protocol.BanMethodUpstreamStateEvent{Method: method}
}

func unbanEvent(method string) *protocol.UnbanMethodUpstreamStateEvent {
	return &protocol.UnbanMethodUpstreamStateEvent{Method: method}
}

func detectedEvent(methods ...string) *protocol.UnsupportedMethodsUpstreamStateEvent {
	return &protocol.UnsupportedMethodsUpstreamStateEvent{Methods: mapset.NewThreadUnsafeSet(methods...)}
}

func TestMethodsRuleBanRemovesTheMethodAndAsksForAnUnban(t *testing.T) {
	rule := newTestMethodsRule(t, &config.MethodsConfig{BanDuration: banDuration})

	change := rule.ban(testUpstreamState(), banEvent("eth_call"))

	assert.True(t, change.changed)
	assert.False(t, supports(change, "eth_call"))
	assert.True(t, supports(change, "eth_getBalance"))
	assert.Equal(t, []delayedEvent{{after: banDuration, event: unbanEvent("eth_call")}}, change.later)
	assert.IsType(t, &protocol.StateUpstreamEvent{}, change.publish)
}

func TestMethodsRuleRepeatedBanIsIgnored(t *testing.T) {
	rule := newTestMethodsRule(t, &config.MethodsConfig{BanDuration: banDuration})
	banned := rule.ban(testUpstreamState(), banEvent("eth_call"))

	repeated := rule.ban(banned.state, banEvent("eth_call"))

	assert.False(t, repeated.changed)
	assert.Empty(t, repeated.later)
}

func TestMethodsRuleDoesNotBanAForceEnabledMethod(t *testing.T) {
	tests := []struct {
		name    string
		enabled string
		method  string
	}{
		{"enabled by its name", "eth_call", "eth_call"},
		// `enable: [trace]` is a group name, not a method name
		{"enabled by its group", "trace", "trace_block"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			rule := newTestMethodsRule(t, &config.MethodsConfig{BanDuration: banDuration, EnableMethods: []string{test.enabled}})

			change := rule.ban(testUpstreamState(), banEvent(test.method))

			assert.False(t, change.changed)
			assert.Empty(t, change.later, "a ban the config enables away must not schedule an unban")

			// the ban was not recorded: the next rebuild of the set still has the method
			rebuilt := rule.detected(change.state, detectedEvent("eth_getLogs"))
			assert.True(t, supports(rebuilt, test.method))
		})
	}
}

func TestMethodsRuleUnbanRestoresTheMethod(t *testing.T) {
	rule := newTestMethodsRule(t, &config.MethodsConfig{BanDuration: banDuration})
	banned := rule.ban(testUpstreamState(), banEvent("eth_call"))

	change := rule.unban(banned.state, unbanEvent("eth_call"))

	assert.True(t, change.changed)
	assert.True(t, supports(change, "eth_call"))
	assert.Empty(t, change.later)
}

func TestMethodsRuleUnbanOfAMethodThatIsNotBannedIsIgnored(t *testing.T) {
	rule := newTestMethodsRule(t, &config.MethodsConfig{BanDuration: banDuration})

	change := rule.unban(testUpstreamState(), unbanEvent("eth_call"))

	assert.False(t, change.changed)
}

func TestMethodsRuleDetectedStripsTheMethods(t *testing.T) {
	rule := newTestMethodsRule(t, &config.MethodsConfig{BanDuration: banDuration})

	change := rule.detected(testUpstreamState(), detectedEvent("trace_block"))

	assert.True(t, change.changed)
	assert.False(t, supports(change, "trace_block"))
	assert.True(t, supports(change, "net_version"))
	assert.Empty(t, change.later)
}

func TestMethodsRuleRepeatedDetectionIsIgnored(t *testing.T) {
	rule := newTestMethodsRule(t, &config.MethodsConfig{BanDuration: banDuration})
	event := detectedEvent("trace_block")
	first := rule.detected(testUpstreamState(), event)

	// a re-detection round that finds the same thing must not wake subscribers
	repeated := rule.detected(first.state, &protocol.UnsupportedMethodsUpstreamStateEvent{Methods: event.Methods.Clone()})

	assert.False(t, repeated.changed)
}

func TestMethodsRuleKeepsItsOwnCopyOfTheDetectedSet(t *testing.T) {
	rule := newTestMethodsRule(t, &config.MethodsConfig{BanDuration: banDuration})
	event := detectedEvent("trace_block")
	first := rule.detected(testUpstreamState(), event)

	event.Methods.Add("eth_call")
	again := rule.detected(first.state, detectedEvent("trace_block"))

	assert.False(t, again.changed, "changing the event's set afterwards must not change what the rule remembers")
}

func TestMethodsRuleUnbanDoesNotRestoreAnUnsupportedMethod(t *testing.T) {
	rule := newTestMethodsRule(t, &config.MethodsConfig{BanDuration: banDuration})
	detected := rule.detected(testUpstreamState(), detectedEvent("trace_block"))
	banned := rule.ban(detected.state, banEvent("eth_call"))
	require.False(t, supports(banned, "eth_call"))

	change := rule.unban(banned.state, unbanEvent("eth_call"))

	assert.True(t, supports(change, "eth_call"), "the ban is lifted")
	assert.False(t, supports(change, "trace_block"), "an unban must not resurrect an unsupported method")
}

func TestMethodsRuleConfigEnableWins(t *testing.T) {
	for _, enabled := range []string{"trace_block", "trace"} {
		t.Run(enabled, func(t *testing.T) {
			rule := newTestMethodsRule(t, &config.MethodsConfig{BanDuration: banDuration, EnableMethods: []string{enabled}})

			change := rule.detected(testUpstreamState(), detectedEvent("trace_block"))

			assert.True(t, supports(change, "trace_block"), "config enable is applied last and must outrank detection")
		})
	}
}

func TestMethodsRuleBuildsWithoutAConfig(t *testing.T) {
	rule := newTestMethodsRule(t, nil)

	change := rule.ban(testUpstreamState(), banEvent("eth_call"))

	assert.True(t, change.changed)
	assert.False(t, supports(change, "eth_call"))
	require.Len(t, change.later, 1)
	assert.Equal(t, time.Duration(0), change.later[0].after)
}

func TestMethodsRuleResetForgetsBansAndDetection(t *testing.T) {
	rule := newTestMethodsRule(t, &config.MethodsConfig{BanDuration: banDuration})
	state := testUpstreamState()
	state = rule.ban(state, banEvent("eth_call")).state
	state = rule.detected(state, detectedEvent("eth_getLogs")).state
	require.False(t, rule.build().HasMethod("eth_call"))
	require.False(t, rule.build().HasMethod("eth_getLogs"))

	rule.Reset()

	assert.True(t, rule.build().HasMethod("eth_call"))
	assert.True(t, rule.build().HasMethod("eth_getLogs"))
	assert.False(t, rule.unban(state, unbanEvent("eth_call")).changed,
		"an unban armed before the reset finds nothing to lift")
}

// Without the generation the first ban's unban, which no reset can cancel, would lift the ban
// made after the reset before its time.
func TestMethodsRuleUnbanArmedBeforeAResetDoesNotLiftANewBan(t *testing.T) {
	rule := newTestMethodsRule(t, &config.MethodsConfig{BanDuration: banDuration})
	first := rule.ban(testUpstreamState(), banEvent("eth_call"))
	require.Len(t, first.later, 1)
	oldUnban := first.later[0].event.(*protocol.UnbanMethodUpstreamStateEvent)

	rule.Reset()
	second := rule.ban(testUpstreamState(), banEvent("eth_call"))
	require.True(t, second.changed)
	require.Len(t, second.later, 1)
	newUnban := second.later[0].event.(*protocol.UnbanMethodUpstreamStateEvent)

	stale := rule.unban(second.state, oldUnban)

	assert.False(t, stale.changed, "an unban of a ban made before the reset lifts nothing")
	assert.False(t, rule.build().HasMethod("eth_call"))

	own := rule.unban(second.state, newUnban)

	assert.True(t, own.changed, "the new ban's own unban lifts it")
	assert.True(t, supports(own, "eth_call"))
}

func TestMethodsRulePermanentBanIsNotLifted(t *testing.T) {
	rule := newTestMethodsRule(t, &config.MethodsConfig{BanDuration: banDuration})
	banned := rule.ban(testUpstreamState(), banEvent("eth_call"))

	permanent := rule.ban(banned.state, &protocol.BanMethodUpstreamStateEvent{Method: "eth_call", Permanent: true})
	assert.Empty(t, permanent.later)

	unbanned := rule.unban(permanent.state, unbanEvent("eth_call"))
	assert.False(t, unbanned.changed)
	assert.False(t, supports(unbanned, "eth_call"))

	rule.Reset()
	assert.True(t, supports(stateChange{state: protocol.UpstreamState{UpstreamMethods: rule.build()}}, "eth_call"))
}
