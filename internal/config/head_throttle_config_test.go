package config

import (
	"testing"
	"time"

	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/stretchr/testify/assert"
)

func TestResolveHeadThrottleDefaultsByMode(t *testing.T) {
	strict := resolveHeadThrottle(nil, StrictMode)
	assert.Equal(t, &HeadThrottleConfig{
		Enabled:           new(true),
		SpeedFactor:       10,
		MinHeadsPerSecond: 10,
		Budget:            new(int64(2000)),
		CheckPeriod:       10 * time.Second,
	}, strict)

	lazy := resolveHeadThrottle(&ChainDefaults{}, DefaultMode)
	assert.False(t, *lazy.Enabled)
	assert.Equal(t, 10.0, lazy.SpeedFactor)
	assert.Equal(t, 10.0, lazy.MinHeadsPerSecond)
	assert.Equal(t, int64(2000), *lazy.Budget)
	assert.Equal(t, 10*time.Second, lazy.CheckPeriod)
}

func TestResolveHeadThrottleExplicitValuesWin(t *testing.T) {
	defaults := &ChainDefaults{HeadThrottle: &HeadThrottleConfig{
		Enabled:           new(true),
		SpeedFactor:       25,
		MinHeadsPerSecond: 40,
		Budget:            new(int64(0)),
		CheckPeriod:       5 * time.Second,
	}}
	assert.Equal(t, defaults.HeadThrottle, resolveHeadThrottle(defaults, DefaultMode))

	off := &ChainDefaults{HeadThrottle: &HeadThrottleConfig{Enabled: new(false)}}
	resolved := resolveHeadThrottle(off, StrictMode)
	assert.False(t, *resolved.Enabled)
	assert.Equal(t, int64(2000), *resolved.Budget)
}

func TestResolveHeadThrottleDoesNotShareTheChainBlock(t *testing.T) {
	defaults := &ChainDefaults{HeadThrottle: &HeadThrottleConfig{SpeedFactor: 25}}
	resolved := resolveHeadThrottle(defaults, StrictMode)

	assert.NotSame(t, defaults.HeadThrottle, resolved)
	// the chain block is not filled in place
	assert.Nil(t, defaults.HeadThrottle.Enabled)
	assert.Nil(t, defaults.HeadThrottle.Budget)
}

func TestHeadThrottleValidate(t *testing.T) {
	tests := []struct {
		name string
		conf HeadThrottleConfig
		err  string
	}{
		{"empty block is valid", HeadThrottleConfig{}, ""},
		{"resolved defaults are valid", *resolveHeadThrottle(nil, StrictMode), ""},
		{"zero budget is valid", HeadThrottleConfig{Budget: new(int64(0))}, ""},
		{"speed factor below one", HeadThrottleConfig{SpeedFactor: 0.5}, "head-throttle speed-factor must be at least 1"},
		{"negative speed factor", HeadThrottleConfig{SpeedFactor: -3}, "head-throttle speed-factor must be at least 1"},
		{"negative minimum", HeadThrottleConfig{MinHeadsPerSecond: -1}, "head-throttle min-heads-per-second must be positive"},
		{"negative budget", HeadThrottleConfig{Budget: new(int64(-1))}, "head-throttle budget must not be negative"},
		{"short check period", HeadThrottleConfig{CheckPeriod: 500 * time.Millisecond}, "head-throttle check-period must be at least 1s"},
		{"negative check period", HeadThrottleConfig{CheckPeriod: -time.Second}, "head-throttle check-period must be at least 1s"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.conf.validate()
			if tt.err == "" {
				assert.NoError(t, err)
				return
			}
			assert.EqualError(t, err, tt.err)
		})
	}
}

func TestChainDefaultsValidateChecksHeadThrottle(t *testing.T) {
	defaults := &ChainDefaults{HeadThrottle: &HeadThrottleConfig{SpeedFactor: 0.5}}
	assert.EqualError(t, defaults.validate(), "head-throttle speed-factor must be at least 1")

	assert.NoError(t, (&ChainDefaults{}).validate())
}

func TestUpstreamSetDefaultsResolvesHeadThrottle(t *testing.T) {
	up := &Upstream{ChainName: chains.ETHEREUM.String()}
	up.setDefaults(&ChainDefaults{HeadThrottle: &HeadThrottleConfig{SpeedFactor: 25}}, StrictMode)

	assert.True(t, *up.HeadThrottle.Enabled)
	assert.Equal(t, 25.0, up.HeadThrottle.SpeedFactor)

	lazy := &Upstream{ChainName: chains.ETHEREUM.String()}
	lazy.setDefaults(nil, DefaultMode)
	assert.False(t, *lazy.HeadThrottle.Enabled)
}
