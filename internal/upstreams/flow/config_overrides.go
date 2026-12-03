package flow

import (
	"github.com/drpcorg/nodecore/internal/config"
	specs "github.com/drpcorg/public/pkg/methods"
)

// ConfigOverrides replaces, for the requests of one execution flow, routing
// decisions the config would otherwise make. The zero value overrides nothing.
type ConfigOverrides struct {
	// BalancingStrategy is used in place of the configured balancing-strategy;
	// empty means as configured.
	BalancingStrategy config.BalancingStrategy
	// SkipLabelBalancing routes the requests as if the chain had no
	// label-balancing: every upstream is a candidate of the balancing strategy.
	SkipLabelBalancing bool
	// SkipCache keeps the response cache out of the requests: no read, no store.
	SkipCache bool
	// Broadcast, MaximumValue and NotNull switch a dispatch policy on or off for
	// the methods that declare it; nil means as configured.
	Broadcast    *bool
	MaximumValue *bool
	NotNull      *bool
}

// dispatch is the request's own on/off choice for a dispatch policy, nil when
// it made none.
func (o ConfigOverrides) dispatch(policy specs.DispatchPolicy) *bool {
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
