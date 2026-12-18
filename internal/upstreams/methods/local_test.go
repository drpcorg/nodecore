package methods_test

import (
	"testing"

	"github.com/drpcorg/nodecore/internal/upstreams/methods"
	specs "github.com/drpcorg/public/pkg/methods"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServedLocallyFollowsTheEthSpec(t *testing.T) {
	require.NoError(t, specs.NewMethodSpecLoader().Load())

	for method, served := range map[string]bool{
		"net_peerCount":   true,
		"eth_syncing":     true,
		"eth_chainId":     true,
		"net_version":     true,
		"web3_sha3":       true,
		"eth_unsubscribe": true,
		"rpc_modules":     false,
		"eth_blockNumber": false,
		"eth_call":        false,
	} {
		assert.Equal(t, served, methods.ServedLocally(specs.GetSpecMethod("eth", method)), method)
	}
	assert.False(t, methods.ServedLocally(specs.GetSpecMethod("solana", "getFirstAvailableBlock")))
	assert.True(t, methods.ServedLocally(specs.GetSpecMethod("starknet", "starknet_chainId")))
	assert.False(t, methods.ServedLocally(nil))
}

func TestLocalHandlerKeepsBuiltInHandlersWithoutSpecHandler(t *testing.T) {
	connectors := []specs.ApiConnectorType{specs.JsonRpcConnector}
	local := func(name string) *specs.Method {
		return specs.MethodWithSettings(name, connectors, &specs.MethodSettings{Local: true}, nil)
	}

	assert.Equal(t, specs.LocalHandlerChainId, methods.LocalHandler(local(specs.EthChainId)))
	assert.Equal(t, specs.LocalHandlerNetVersion, methods.LocalHandler(local(specs.NetVersion)))
	assert.Empty(t, methods.LocalHandler(local("eth_unsubscribe")))
	assert.True(t, methods.ServedLocally(local("eth_unsubscribe")))
	notLocal := specs.MethodWithSettings(specs.EthChainId, connectors, &specs.MethodSettings{}, nil)
	assert.Empty(t, methods.LocalHandler(notLocal))
}
