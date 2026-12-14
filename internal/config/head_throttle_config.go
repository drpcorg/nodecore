package config

import (
	"errors"
	"time"
)

// HeadThrottleConfig limits how fast a subscription-driven head (websocket or gRPC stream)
// may feed heads into nodecore. A node that replays history delivers heads far faster than
// the chain produces them; past the limit only the newest head is passed on, the rest are
// skipped.
//
// The limit is SpeedFactor times the chain's expected block rate, but never under
// MinHeadsPerSecond: the floor keeps a chain whose expected-block-time is out of date from
// being limited while it is healthy. Budget is how many blocks above the limit an upstream
// may deliver before it is limited, so bursts and reconnect jumps pass untouched.
// CheckPeriod is how often the head's speed is measured.
//
// In a chain's defaults a zero SpeedFactor, MinHeadsPerSecond or CheckPeriod and a nil
// Enabled or Budget mean "not set". The copy resolved onto an Upstream has every field set.
type HeadThrottleConfig struct {
	Enabled           *bool         `yaml:"enabled,omitempty"`
	SpeedFactor       float64       `yaml:"speed-factor,omitempty"`
	MinHeadsPerSecond float64       `yaml:"min-heads-per-second,omitempty"`
	Budget            *int64        `yaml:"budget,omitempty"`
	CheckPeriod       time.Duration `yaml:"check-period,omitempty"`
}

const (
	defaultHeadThrottleSpeedFactor       = 10
	defaultHeadThrottleMinHeadsPerSecond = 10
	defaultHeadThrottleBudget            = 2000
	defaultHeadThrottleCheckPeriod       = 10 * time.Second
	minHeadThrottleCheckPeriod           = time.Second
)

func (h *HeadThrottleConfig) validate() error {
	if h.SpeedFactor != 0 && h.SpeedFactor < 1 {
		return errors.New("head-throttle speed-factor must be at least 1")
	}
	if h.MinHeadsPerSecond < 0 {
		return errors.New("head-throttle min-heads-per-second must be positive")
	}
	if h.Budget != nil && *h.Budget < 0 {
		return errors.New("head-throttle budget must not be negative")
	}
	if h.CheckPeriod != 0 && h.CheckPeriod < minHeadThrottleCheckPeriod {
		return errors.New("head-throttle check-period must be at least 1s")
	}
	return nil
}

// resolveHeadThrottle builds the head throttle settings of one upstream from its chain's
// defaults. Unset numbers fall back to the built-in defaults; an unset Enabled follows the
// upstream mode - on in strict mode, off in default mode. The result is always a new value:
// it is stored on the upstream, and the chain's own block must stay as it was written.
func resolveHeadThrottle(defaults *ChainDefaults, upstreamMode UpstreamMode) *HeadThrottleConfig {
	resolved := &HeadThrottleConfig{
		Enabled:           new(upstreamMode.IsStrict()),
		SpeedFactor:       defaultHeadThrottleSpeedFactor,
		MinHeadsPerSecond: defaultHeadThrottleMinHeadsPerSecond,
		Budget:            new(int64(defaultHeadThrottleBudget)),
		CheckPeriod:       defaultHeadThrottleCheckPeriod,
	}
	if defaults == nil || defaults.HeadThrottle == nil {
		return resolved
	}

	chainThrottle := defaults.HeadThrottle
	if chainThrottle.Enabled != nil {
		resolved.Enabled = new(*chainThrottle.Enabled)
	}
	if chainThrottle.SpeedFactor != 0 {
		resolved.SpeedFactor = chainThrottle.SpeedFactor
	}
	if chainThrottle.MinHeadsPerSecond != 0 {
		resolved.MinHeadsPerSecond = chainThrottle.MinHeadsPerSecond
	}
	if chainThrottle.Budget != nil {
		resolved.Budget = new(*chainThrottle.Budget)
	}
	if chainThrottle.CheckPeriod != 0 {
		resolved.CheckPeriod = chainThrottle.CheckPeriod
	}
	return resolved
}
