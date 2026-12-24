package config

import (
	"testing"

	specs "github.com/drpcorg/public/pkg/methods"
	"github.com/stretchr/testify/assert"
)

func TestUpstreamModeProfiles(t *testing.T) {
	tests := []struct {
		mode                    UpstreamMode
		valid, strict, provider bool
	}{
		{DefaultMode, true, false, false},
		{StrictMode, true, true, false},
		{ProviderMode, true, true, true},
		{UpstreamMode("wrong"), false, false, false},
	}
	for _, test := range tests {
		t.Run(string(test.mode), func(t *testing.T) {
			assert.Equal(t, test.valid, test.mode.Validate() == nil)
			assert.Equal(t, test.strict, test.mode.IsStrict())
			assert.Equal(t, test.provider, test.mode.IsProvider())
		})
	}
	assert.Equal(t, UpstreamMode("provider"), ProviderMode)
}

func TestProviderModePicksTheStrictConnector(t *testing.T) {
	upstream := &Upstream{Connectors: []*ApiConnectorConfig{
		{Type: "json-rpc", Url: "https://test.com"},
		{Type: "websocket", Url: "wss://test.com"},
	}}
	assert.Equal(t, specs.WebsocketConnector, upstream.GetBestConnector(ProviderMode))
	assert.Equal(t, upstream.GetBestConnector(StrictMode), upstream.GetBestConnector(ProviderMode))
}
