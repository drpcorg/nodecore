package protocol

import (
	"github.com/drpcorg/nodecore/internal/config"
	specs "github.com/drpcorg/public/pkg/methods"
)

// ConfigOverrides replaces, for one request, decisions the config would
// otherwise make. The zero value overrides nothing.
type ConfigOverrides struct {
	// BalancingStrategy is used in place of the configured balancing-strategy;
	// empty means as configured.
	BalancingStrategy config.BalancingStrategy
	// SkipLabelBalancing routes the request as if the chain had no
	// label-balancing: every upstream is a candidate of the balancing strategy.
	SkipLabelBalancing bool
	// SkipCache keeps the response cache out of the request: no read, no store.
	SkipCache bool
	// Broadcast, MaximumValue and NotNull switch a dispatch policy on or off for
	// the methods that declare it; nil means as configured.
	Broadcast    *bool
	MaximumValue *bool
	NotNull      *bool
	// SkipRetry runs the request without the flow-level retry.
	SkipRetry bool
	// SkipHedge runs the request without the flow-level hedge.
	SkipHedge bool
	// SkipUpstreamRetry sends the request to an upstream once, without that
	// upstream's own retry.
	SkipUpstreamRetry bool
}

// Dispatch is the request's own on/off choice for a dispatch policy, nil when
// it made none.
func (o ConfigOverrides) Dispatch(policy specs.DispatchPolicy) *bool {
	switch policy {
	case specs.DispatchBroadcast:
		return o.Broadcast
	case specs.DispatchMaximumValue:
		return o.MaximumValue
	case specs.DispatchNotNull:
		return o.NotNull
	default:
		return nil
	}
}

// RequestOptions is what the caller asked about how its request is served. It
// is filled before the request enters the execution flow and only read after.
type RequestOptions struct {
	overrides ConfigOverrides
}

func (o *RequestOptions) ConfigOverrides() ConfigOverrides {
	return o.overrides
}

// SetConfigOverrides replaces the overrides of the request. Call it before the
// request enters the execution flow: they are read without a lock.
func (o *RequestOptions) SetConfigOverrides(overrides ConfigOverrides) {
	o.overrides = overrides
}
