package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestUpstreamLowerBoundsParse(t *testing.T) {
	var cfg UpstreamConfig
	err := yaml.Unmarshal([]byte(`
upstreams:
  - id: eth-upstream
    chain: ethereum
    lower-bounds:
      state: 1
      proof: 7
`), &cfg)

	require.NoError(t, err)
	require.Len(t, cfg.Upstreams, 1)
	assert.Equal(t, UpstreamLowerBounds{"state": FixedBound(1), "proof": FixedBound(7)}, cfg.Upstreams[0].LowerBounds)
}

func TestUpstreamLowerBoundsParseKinds(t *testing.T) {
	var cfg UpstreamConfig
	err := yaml.Unmarshal([]byte(`
upstreams:
  - id: bsc-minimal
    chain: bsc
    lower-bounds:
      block: {type: head, value: -10064}
      receipts: {type: HEAD, value: -64}
      state: {type: fixed, value: 5}
      tx: 9
`), &cfg)

	require.NoError(t, err)
	assert.Equal(t, UpstreamLowerBounds{
		"block":    HeadBound(-10064),
		"receipts": HeadBound(-64),
		"state":    FixedBound(5),
		"tx":       FixedBound(9),
	}, cfg.Upstreams[0].LowerBounds)
}

func TestUpstreamLowerBoundsRejectNonIntegerValue(t *testing.T) {
	var cfg UpstreamConfig
	err := yaml.Unmarshal([]byte(`
upstreams:
  - id: eth-upstream
    chain: ethereum
    lower-bounds:
      state: abc
`), &cfg)

	var typeErr *yaml.TypeError
	assert.ErrorAs(t, err, &typeErr)
}

func TestUpstreamLowerBoundsValidation(t *testing.T) {
	tests := []struct {
		name   string
		bounds UpstreamLowerBounds
		err    string
	}{
		{name: "all types", bounds: UpstreamLowerBounds{
			"slot": FixedBound(1), "state": FixedBound(1), "receipts": FixedBound(1), "tx": FixedBound(1), "block": FixedBound(1),
			"logs": FixedBound(1), "trace": FixedBound(1), "proof": FixedBound(1), "epoch": FixedBound(1), "blob": FixedBound(1),
		}},
		{
			name:   "unknown key",
			bounds: UpstreamLowerBounds{"foo": FixedBound(1)},
			err:    "lower-bounds: unknown bound type 'foo', allowed: slot, state, receipts, tx, block, logs, trace, proof, epoch, blob",
		},
		{
			name:   "keys are case-sensitive",
			bounds: UpstreamLowerBounds{"State": FixedBound(1)},
			err:    "lower-bounds: unknown bound type 'State', allowed: slot, state, receipts, tx, block, logs, trace, proof, epoch, blob",
		},
		{
			name:   "unknown bound type is not configurable",
			bounds: UpstreamLowerBounds{"unknown": FixedBound(1)},
			err:    "lower-bounds: unknown bound type 'unknown', allowed: slot, state, receipts, tx, block, logs, trace, proof, epoch, blob",
		},
		{name: "zero", bounds: UpstreamLowerBounds{"state": FixedBound(0)}, err: "lower-bounds: bound 'state' must be >= 1, got 0"},
		{name: "negative", bounds: UpstreamLowerBounds{"tx": FixedBound(-5)}, err: "lower-bounds: bound 'tx' must be >= 1, got -5"},
		{name: "head", bounds: UpstreamLowerBounds{"block": HeadBound(-10064)}},
		{name: "head zero", bounds: UpstreamLowerBounds{"block": HeadBound(0)}, err: "lower-bounds: head bound 'block' must be negative, got 0"},
		{name: "head positive", bounds: UpstreamLowerBounds{"block": HeadBound(5)}, err: "lower-bounds: head bound 'block' must be negative, got 5"},
		{
			name:   "unknown kind",
			bounds: UpstreamLowerBounds{"block": {Type: "latest", Value: -1}},
			err:    "lower-bounds: bound 'block' has unknown type 'latest', allowed: fixed, head",
		},
		{
			name:   "missing kind",
			bounds: UpstreamLowerBounds{"block": {Value: -1}},
			err:    "lower-bounds: bound 'block' has unknown type '', allowed: fixed, head",
		},
		{
			name:   "first invalid key in sorted order is reported",
			bounds: UpstreamLowerBounds{"tx": FixedBound(0), "block": FixedBound(0), "state": FixedBound(0)},
			err:    "lower-bounds: bound 'block' must be >= 1, got 0",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			upstream := &Upstream{LowerBounds: tt.bounds}
			for range 20 {
				err := upstream.validateLowerBounds()
				if tt.err == "" {
					require.NoError(t, err)
				} else {
					require.EqualError(t, err, tt.err)
				}
			}
		})
	}
}

func TestUpstreamLowerBoundsMarshalRoundTrip(t *testing.T) {
	bounds := UpstreamLowerBounds{"state": FixedBound(5), "block": HeadBound(-10064)}

	data, err := yaml.Marshal(bounds)
	require.NoError(t, err)
	assert.Equal(t, "block:\n    type: head\n    value: -10064\nstate: 5\n", string(data))

	var parsed UpstreamLowerBounds
	require.NoError(t, yaml.Unmarshal(data, &parsed))
	assert.Equal(t, bounds, parsed)
}
