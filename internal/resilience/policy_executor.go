package resilience

import (
	"slices"

	"github.com/drpcorg/nodecore/internal/config"
	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/failsafe-go/failsafe-go"
)

type PolicyName string

const (
	PolicyHedge PolicyName = "hedge"
	PolicyRetry PolicyName = "retry"
)

// The policies of each level, outermost first. A level applies only the
// policies its list names. Hedge wraps retry: every hedged copy runs its own
// retry loop.
var (
	flowPolicyOrder     = []PolicyName{PolicyHedge, PolicyRetry}
	upstreamPolicyOrder = []PolicyName{PolicyRetry}
)

// PolicyExecutor is the failsafe setup of one level (the flow, or one
// upstream): the executor built from the config, and the policies it was
// built from, so a request can run with some of them left out.
type PolicyExecutor[R any] struct {
	base     failsafe.Executor[R]
	policies map[PolicyName]failsafe.Policy[R]
	order    []PolicyName
}

// NewPolicyExecutor takes the order the policies wrap each other in,
// outermost first, and the configured policies by name. A name of the order
// that has no policy is not configured and is left out.
func NewPolicyExecutor[R any](order []PolicyName, policies map[PolicyName]failsafe.Policy[R]) *PolicyExecutor[R] {
	executor := &PolicyExecutor[R]{
		policies: policies,
		order:    order,
	}
	executor.base = executor.compose(nil)
	return executor
}

// NewFlowPolicyExecutor builds the flow-level setup: the hedge and the retry
// of upstream-config.failsafe-config, each only when it is configured.
func NewFlowPolicyExecutor(cfg *config.FailsafeConfig) *PolicyExecutor[*protocol.ResponseHolderWrapper] {
	policies := make(map[PolicyName]failsafe.Policy[*protocol.ResponseHolderWrapper])
	if cfg.HedgeConfig != nil {
		policies[PolicyHedge] = CreateFlowParallelHedgePolicy(cfg.HedgeConfig)
	}
	if cfg.RetryConfig != nil {
		policies[PolicyRetry] = CreateFlowRetryPolicy(cfg.RetryConfig)
	}
	return NewPolicyExecutor(flowPolicyOrder, policies)
}

// NewUpstreamPolicyExecutor builds the setup of one upstream: the retry of its
// own failsafe-config, when it is configured.
func NewUpstreamPolicyExecutor(cfg *config.FailsafeConfig) *PolicyExecutor[protocol.ResponseHolder] {
	policies := make(map[PolicyName]failsafe.Policy[protocol.ResponseHolder])
	if cfg.RetryConfig != nil {
		policies[PolicyRetry] = CreateUpstreamRetryPolicy(cfg.RetryConfig)
	}
	return NewPolicyExecutor(upstreamPolicyOrder, policies)
}

// SkippedFlowPolicies names the flow-level policies the request runs without.
func SkippedFlowPolicies(overrides protocol.ConfigOverrides) []PolicyName {
	var skipped []PolicyName
	if overrides.SkipHedge {
		skipped = append(skipped, PolicyHedge)
	}
	if overrides.SkipRetry {
		skipped = append(skipped, PolicyRetry)
	}
	return skipped
}

// SkippedUpstreamPolicies names the upstream-level policies the request runs
// without.
func SkippedUpstreamPolicies(overrides protocol.ConfigOverrides) []PolicyName {
	if overrides.SkipUpstreamRetry {
		return []PolicyName{PolicyRetry}
	}
	return nil
}

// Base is the executor as configured.
func (p *PolicyExecutor[R]) Base() failsafe.Executor[R] {
	return p.base
}

// Without is the configured executor minus the named policies. A name the
// level does not have is ignored.
func (p *PolicyExecutor[R]) Without(skipped ...PolicyName) failsafe.Executor[R] {
	if len(skipped) == 0 {
		return p.base
	}
	return p.compose(skipped)
}

func (p *PolicyExecutor[R]) compose(skipped []PolicyName) failsafe.Executor[R] {
	chain := make([]failsafe.Policy[R], 0, len(p.order))
	for _, name := range p.order {
		configured, ok := p.policies[name]
		if !ok || slices.Contains(skipped, name) {
			continue
		}
		chain = append(chain, configured)
	}
	return failsafe.With[R](chain...)
}
