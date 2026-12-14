package upstreams

import (
	"regexp"
	"testing"

	"github.com/drpcorg/nodecore/internal/config"
	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func keyTestConfig() *config.Upstream {
	return &config.Upstream{
		Id:        "eth-1",
		ChainName: "ethereum",
		Connectors: []*config.ApiConnectorConfig{
			{Type: "websocket", Url: "ws://node.example:8546"},
			{Type: "json-rpc", Url: "http://node.example:8545"},
		},
	}
}

// The expected key is written out: it was computed outside this code, as the
// first 6 bytes of the SHA-256 of
// "2:v18:ethereum8:json-rpc24:http://node.example:85459:websocket22:ws://node.example:8546".
// A change of the scheme changes every key a client has stored, so it must
// not pass unnoticed.
func TestUpstreamKeyOfAFixedConfig(t *testing.T) {
	assert.Equal(t, "eth-1-4b945076de82", upstreamKey(keyTestConfig(), chains.ETHEREUM))
}

func TestUpstreamKeyFormat(t *testing.T) {
	conf := keyTestConfig()
	conf.Id = "my-up_stream.1"

	assert.Regexp(t, regexp.MustCompile(`^my-up_stream\.1-[0-9a-f]{12}$`), upstreamKey(conf, chains.ETHEREUM))
}

func TestUpstreamKeyIsStable(t *testing.T) {
	assert.Equal(t, upstreamKey(keyTestConfig(), chains.ETHEREUM), upstreamKey(keyTestConfig(), chains.ETHEREUM))
}

func TestUpstreamKeyIgnoresConnectorOrder(t *testing.T) {
	reordered := keyTestConfig()
	reordered.Connectors[0], reordered.Connectors[1] = reordered.Connectors[1], reordered.Connectors[0]

	assert.Equal(t, upstreamKey(keyTestConfig(), chains.ETHEREUM), upstreamKey(reordered, chains.ETHEREUM))
}

func TestUpstreamKeyOfAChainAlias(t *testing.T) {
	configured := chains.GetChain("ethereum")
	require.NotEmpty(t, configured.ShortNames)
	for _, alias := range configured.ShortNames {
		aliased := keyTestConfig()
		aliased.ChainName = alias

		assert.Equal(t, upstreamKey(keyTestConfig(), chains.ETHEREUM), upstreamKey(aliased, chains.GetChain(alias).Chain), alias)
	}
}

func TestUpstreamKeyChangesWithTheEndpoint(t *testing.T) {
	base := upstreamKey(keyTestConfig(), chains.ETHEREUM)

	otherUrl := keyTestConfig()
	otherUrl.Connectors[1].Url = "http://other.example:8545"
	otherType := keyTestConfig()
	otherType.Connectors[0].Type = "rest"
	fewerConnectors := keyTestConfig()
	fewerConnectors.Connectors = fewerConnectors.Connectors[:1]
	otherId := keyTestConfig()
	otherId.Id = "eth-2"

	assert.NotEqual(t, base, upstreamKey(otherUrl, chains.ETHEREUM))
	assert.NotEqual(t, base, upstreamKey(otherType, chains.ETHEREUM))
	assert.NotEqual(t, base, upstreamKey(fewerConnectors, chains.ETHEREUM))
	assert.NotEqual(t, base, upstreamKey(keyTestConfig(), chains.POLYGON))
	assert.NotEqual(t, base, upstreamKey(otherId, chains.ETHEREUM))
}

// The two configs join to the same text, "ab" + "c" and "a" + "bc"; the length
// in front of every part keeps their keys apart.
func TestUpstreamKeySeparatesItsParts(t *testing.T) {
	first := &config.Upstream{Id: "up", Connectors: []*config.ApiConnectorConfig{{Type: "ab", Url: "c"}}}
	second := &config.Upstream{Id: "up", Connectors: []*config.ApiConnectorConfig{{Type: "a", Url: "bc"}}}

	assert.NotEqual(t, upstreamKey(first, chains.ETHEREUM), upstreamKey(second, chains.ETHEREUM))
}

func TestUpstreamKeyIgnoresTheOtherSettings(t *testing.T) {
	changed := keyTestConfig()
	changed.Connectors[0].Headers = map[string]string{"Authorization": "Bearer secret"}
	changed.Connectors[0].Ca = "/etc/ca.pem"
	changed.Connectors[1].ResponseHeaderDeny = []string{"x-internal"}
	changed.HeadConnector = "websocket"
	changed.PollInterval = 12345
	changed.Methods = &config.MethodsConfig{}
	changed.FailsafeConfig = &config.FailsafeConfig{}
	changed.RateLimitBudget = "budget"
	changed.GroupLabels = []string{"archive"}
	changed.Labels = config.UpstreamLabels{"provider": "some"}
	changed.LowerBounds = config.UpstreamLowerBounds{"state": config.FixedBound(100)}

	assert.Equal(t, upstreamKey(keyTestConfig(), chains.ETHEREUM), upstreamKey(changed, chains.ETHEREUM))
}

func TestNewGenericUpstreamStateCarriesItsKey(t *testing.T) {
	upstream := newUpstreamWithLabelsDetection(t, nil, true)

	state := upstream.GetUpstreamState()

	// the helper builds upstream "u1" on ethereum without connectors, and nothing else of
	// its config goes into the key
	assert.Equal(t, upstreamKey(&config.Upstream{Id: "u1"}, chains.ETHEREUM), state.UpstreamKey)
	assert.Regexp(t, regexp.MustCompile(`^u1-[0-9a-f]{12}$`), state.UpstreamKey)
	assert.Equal(t, "0000c", state.UpstreamIndex)
}
