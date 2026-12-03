package emerald

import (
	"github.com/drpcorg/nodecore/internal/config"
	"github.com/drpcorg/nodecore/internal/upstreams/flow"
	"github.com/drpcorg/public/pkg/dshackle"
)

// mapConfigOverrides turns the config overrides of a NativeCall request into
// the flow's. Nothing is rejected: a field the client left out, a strategy
// number this build does not know, and `true` for a setting that can only be
// switched off all leave the configured value in place.
func mapConfigOverrides(overrides *dshackle.ConfigOverrides) flow.ConfigOverrides {
	if overrides == nil {
		return flow.ConfigOverrides{}
	}
	mapped := flow.ConfigOverrides{
		BalancingStrategy:  mapBalancingStrategy(overrides.GetBalancingStrategy()),
		SkipLabelBalancing: switchedOff(overrides.LabelBalancing),
		SkipCache:          switchedOff(overrides.Cache),
	}
	if dispatch := overrides.GetDispatch(); dispatch != nil {
		mapped.Broadcast = dispatch.Broadcast
		mapped.MaximumValue = dispatch.MaximumValue
		mapped.NotNull = dispatch.NotNull
	}
	return mapped
}

func mapBalancingStrategy(strategy dshackle.BalancingStrategy) config.BalancingStrategy {
	switch strategy {
	case dshackle.BalancingStrategy_BALANCING_STRATEGY_BASE:
		return config.BaseBalancingStrategy
	case dshackle.BalancingStrategy_BALANCING_STRATEGY_RATING:
		return config.RatingBalancingStrategy
	default:
		return ""
	}
}

// switchedOff reports an optional flag that is present and false; the
// generated getter cannot tell that from a flag that was not sent.
func switchedOff(flag *bool) bool {
	return flag != nil && !*flag
}
