package resilience

import (
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/drpcorg/nodecore/internal/config"
	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/failsafe-go/failsafe-go"
	"github.com/failsafe-go/failsafe-go/common"
	"github.com/failsafe-go/failsafe-go/policy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordingPolicy notes its name when an execution enters it, so a test sees
// which policies wrap a call and in what order.
type recordingPolicy struct {
	name  string
	calls *[]string
}

type recordingExecutor struct {
	*policy.BaseExecutor[string]
	recordingPolicy
}

func (p recordingPolicy) ToExecutor(_ string) any {
	e := &recordingExecutor{BaseExecutor: &policy.BaseExecutor[string]{}, recordingPolicy: p}
	e.Executor = e
	return e
}

func (e *recordingExecutor) Apply(innerFn func(failsafe.Execution[string]) *common.PolicyResult[string]) func(failsafe.Execution[string]) *common.PolicyResult[string] {
	return func(exec failsafe.Execution[string]) *common.PolicyResult[string] {
		*e.calls = append(*e.calls, e.name)
		return innerFn(exec)
	}
}

// recordingSetup is a policy executor with the order a, b, c where only a and
// b are configured; calls collects the names of the policies an execution
// entered.
func recordingSetup() (*PolicyExecutor[string], *[]string) {
	calls := &[]string{}
	return NewPolicyExecutor(
		[]PolicyName{"a", "b", "c"},
		map[PolicyName]failsafe.Policy[string]{
			"b": recordingPolicy{name: "b", calls: calls},
			"a": recordingPolicy{name: "a", calls: calls},
		},
	), calls
}

func run(t *testing.T, executor failsafe.Executor[string]) int {
	t.Helper()
	runs := 0
	result, err := executor.Get(func() (string, error) {
		runs++
		return "ok", nil
	})
	require.NoError(t, err)
	assert.Equal(t, "ok", result)
	return runs
}

func TestPolicyExecutorBaseFollowsOrder(t *testing.T) {
	executor, calls := recordingSetup()

	run(t, executor.Base())

	assert.Equal(t, []string{"a", "b"}, *calls)
}

func TestPolicyExecutorWithoutOnePolicy(t *testing.T) {
	executor, calls := recordingSetup()

	run(t, executor.Without("a"))

	assert.Equal(t, []string{"b"}, *calls)
}

func TestPolicyExecutorWithoutAllPolicies(t *testing.T) {
	executor, calls := recordingSetup()

	runs := run(t, executor.Without("a", "b"))

	assert.Empty(t, *calls)
	assert.Equal(t, 1, runs)
}

func TestPolicyExecutorWithoutUnknownOrUnconfigured(t *testing.T) {
	for _, name := range []PolicyName{"zzz", "c"} {
		t.Run(string(name), func(t *testing.T) {
			executor, calls := recordingSetup()

			run(t, executor.Without(name))

			assert.Equal(t, []string{"a", "b"}, *calls)
		})
	}
}

func TestPolicyExecutorWithoutNothingIsBase(t *testing.T) {
	executor, _ := recordingSetup()

	assert.Same(t, executor.Base(), executor.Without())
}

func TestPolicyExecutorNoPoliciesRunsOnce(t *testing.T) {
	executor := NewPolicyExecutor([]PolicyName{"a"}, map[PolicyName]failsafe.Policy[string]{})

	runs := run(t, executor.Base())

	assert.Equal(t, 1, runs)
}

func registered[R any](executor *PolicyExecutor[R]) []PolicyName {
	names := make([]PolicyName, 0, len(executor.policies))
	for name := range executor.policies {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func fullFailsafeConfig() *config.FailsafeConfig {
	return &config.FailsafeConfig{
		RetryConfig: &config.RetryConfig{Attempts: 3},
		HedgeConfig: &config.HedgeConfig{Delay: time.Second, Count: 2},
	}
}

func TestNewFlowPolicyExecutorRegistersConfigured(t *testing.T) {
	tests := []struct {
		name     string
		cfg      *config.FailsafeConfig
		expected []PolicyName
	}{
		{name: "nothing configured", cfg: &config.FailsafeConfig{}, expected: []PolicyName{}},
		{name: "retry only", cfg: &config.FailsafeConfig{RetryConfig: &config.RetryConfig{Attempts: 3}}, expected: []PolicyName{PolicyRetry}},
		{name: "retry and hedge", cfg: fullFailsafeConfig(), expected: []PolicyName{PolicyHedge, PolicyRetry}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			executor := NewFlowPolicyExecutor(test.cfg)

			assert.Equal(t, test.expected, registered(executor))
		})
	}
}

func TestNewUpstreamPolicyExecutorRegistersRetryOnly(t *testing.T) {
	executor := NewUpstreamPolicyExecutor(fullFailsafeConfig())

	assert.Equal(t, []PolicyName{PolicyRetry}, registered(executor))
}

// The primary copy is slow, so a hedged copy is started; its first attempt
// fails with a retryable error. With the hedge around the retry the copy
// retries on its own and answers. The other way round the failed copy would
// end the hedge's part and the answer would be the slow primary's.
func TestFlowPolicyExecutorHedgeWrapsRetry(t *testing.T) {
	executor := NewFlowPolicyExecutor(&config.FailsafeConfig{
		HedgeConfig: &config.HedgeConfig{Delay: 50 * time.Millisecond, Count: 1},
		RetryConfig: &config.RetryConfig{Attempts: 2},
	})
	answer := func(upstreamId string, response protocol.ResponseHolder) *protocol.ResponseHolderWrapper {
		return &protocol.ResponseHolderWrapper{UpstreamId: upstreamId, Response: response}
	}
	ok := protocol.NewSimpleHttpUpstreamResponse("1", []byte(`1`), protocol.JsonRpc)
	retryable := protocol.NewReplyError("1", protocol.ServerError(), protocol.JsonRpc, protocol.PartialFailure)
	calls := atomic.Int32{}

	result, err := executor.Base().GetWithExecution(func(exec failsafe.Execution[*protocol.ResponseHolderWrapper]) (*protocol.ResponseHolderWrapper, error) {
		switch calls.Add(1) {
		case 1:
			select {
			case <-exec.Canceled():
			case <-time.After(time.Second):
			}
			return answer("primary", ok), nil
		case 2:
			return answer("hedged copy, first attempt", retryable), nil
		default:
			return answer("hedged copy, second attempt", ok), nil
		}
	})

	require.NoError(t, err)
	assert.Equal(t, "hedged copy, second attempt", result.UpstreamId)
	assert.Equal(t, int32(3), calls.Load())
}

// a policy that is registered but missing from its level's order would never
// be applied
func TestBuildersRegisterOnlyOrderedPolicies(t *testing.T) {
	flowExecutor := NewFlowPolicyExecutor(fullFailsafeConfig())
	for _, name := range registered(flowExecutor) {
		assert.Contains(t, flowExecutor.order, name)
	}

	upstreamExecutor := NewUpstreamPolicyExecutor(fullFailsafeConfig())
	for _, name := range registered(upstreamExecutor) {
		assert.Contains(t, upstreamExecutor.order, name)
	}
}

func TestSkippedFlowPolicies(t *testing.T) {
	tests := []struct {
		name      string
		overrides protocol.ConfigOverrides
		expected  []PolicyName
	}{
		{name: "nothing overridden", overrides: protocol.ConfigOverrides{}, expected: nil},
		{name: "retry off", overrides: protocol.ConfigOverrides{SkipRetry: true}, expected: []PolicyName{PolicyRetry}},
		{name: "hedge off", overrides: protocol.ConfigOverrides{SkipHedge: true}, expected: []PolicyName{PolicyHedge}},
		{
			name:      "both off",
			overrides: protocol.ConfigOverrides{SkipRetry: true, SkipHedge: true},
			expected:  []PolicyName{PolicyHedge, PolicyRetry},
		},
		{name: "upstream retry is another level", overrides: protocol.ConfigOverrides{SkipUpstreamRetry: true}, expected: nil},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.expected, SkippedFlowPolicies(test.overrides))
		})
	}
}

func TestSkippedUpstreamPolicies(t *testing.T) {
	tests := []struct {
		name      string
		overrides protocol.ConfigOverrides
		expected  []PolicyName
	}{
		{name: "nothing overridden", overrides: protocol.ConfigOverrides{}, expected: nil},
		{name: "upstream retry off", overrides: protocol.ConfigOverrides{SkipUpstreamRetry: true}, expected: []PolicyName{PolicyRetry}},
		{
			name:      "flow switches are another level",
			overrides: protocol.ConfigOverrides{SkipRetry: true, SkipHedge: true},
			expected:  nil,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.expected, SkippedUpstreamPolicies(test.overrides))
		})
	}
}
