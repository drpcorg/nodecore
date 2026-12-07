package protocol_test

import (
	"testing"

	"github.com/drpcorg/nodecore/internal/config"
	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/pkg/chains"
	specs "github.com/drpcorg/public/pkg/methods"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRequestOptionsZeroForEveryHolder(t *testing.T) {
	jsonBody := protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: "eth_call"}
	withSpecMethod, err := protocol.NewUpstreamJsonRpcRequestWithSpecMethod("eth_call", nil, nil)
	require.NoError(t, err)
	internalJsonRpc, err := protocol.NewInternalUpstreamJsonRpcRequest("eth_call", nil, chains.ETHEREUM)
	require.NoError(t, err)
	internalSub, err := protocol.NewInternalSubUpstreamJsonRpcRequest("eth_subscribe", nil, chains.ETHEREUM)
	require.NoError(t, err)

	holders := map[string]protocol.RequestHolder{
		"json-rpc":                  protocol.NewUpstreamJsonRpcRequest("1", jsonBody, false, ""),
		"json-rpc stream":           protocol.NewStreamUpstreamJsonRpcRequest("1", jsonBody, ""),
		"json-rpc with spec method": withSpecMethod,
		"json-rpc internal":         internalJsonRpc,
		"json-rpc internal sub":     internalSub,
		"json-rpc literal":          &protocol.UpstreamJsonRpcRequest{},
		"rest":                      protocol.NewUpstreamRestRequest("1", "GET#/v2/status", nil, nil, ""),
		"rest stream":               protocol.NewStreamUpstreamRestRequest("1", "GET#/v2/status", nil, nil, ""),
		"rest internal":             protocol.NewInternalUpstreamRestRequest("GET#/v2/status", nil, chains.ALGORAND),
		"rest internal with body":   protocol.NewInternalUpstreamRestRequestWithBody("POST#/v2/status", nil, []byte(`{}`), chains.ALGORAND),
		"rest literal":              &protocol.UpstreamRestRequest{},
		"grpc":                      protocol.NewUpstreamGrpcRequest("1", "/svc/Method", nil, nil, ""),
		"grpc internal":             protocol.NewInternalUpstreamGrpcRequest("/svc/Method", nil, chains.SUI),
		"grpc literal":              &protocol.UpstreamGrpcRequest{},
	}

	for name, holder := range holders {
		t.Run(name, func(t *testing.T) {
			require.NotNil(t, holder.RequestOptions())
			assert.Equal(t, protocol.ConfigOverrides{}, holder.RequestOptions().ConfigOverrides())
		})
	}
}

func TestRequestOptionsSetThenGet(t *testing.T) {
	request := protocol.NewUpstreamJsonRpcRequest("1", protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: "eth_call"}, false, "")
	overrides := protocol.ConfigOverrides{SkipCache: true, Broadcast: new(false)}

	request.RequestOptions().SetConfigOverrides(overrides)

	assert.Equal(t, overrides, request.RequestOptions().ConfigOverrides())
}

func TestRequestHashIgnoresConfigOverrides(t *testing.T) {
	overrides := protocol.ConfigOverrides{
		SkipCache:          true,
		SkipLabelBalancing: true,
		BalancingStrategy:  config.BaseBalancingStrategy,
	}
	jsonBody := protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: "eth_call", Params: []byte(`[{"to":"0x1"},"latest"]`)}
	params := &protocol.RequestParams{QueryParams: map[string][]string{"a": {"b"}}}

	pairs := map[string][2]protocol.RequestHolder{
		"json-rpc": {
			protocol.NewUpstreamJsonRpcRequest("1", jsonBody, false, ""),
			protocol.NewUpstreamJsonRpcRequest("1", jsonBody, false, ""),
		},
		"rest": {
			protocol.NewUpstreamRestRequest("1", "GET#/v2/status", params, []byte(`{}`), ""),
			protocol.NewUpstreamRestRequest("1", "GET#/v2/status", params, []byte(`{}`), ""),
		},
		"grpc": {
			protocol.NewUpstreamGrpcRequest("1", "/svc/Method", params, []byte{1, 2}, ""),
			protocol.NewUpstreamGrpcRequest("1", "/svc/Method", params, []byte{1, 2}, ""),
		},
	}

	for name, pair := range pairs {
		t.Run(name, func(t *testing.T) {
			pair[1].RequestOptions().SetConfigOverrides(overrides)

			assert.NotEmpty(t, pair[0].RequestHash())
			assert.Equal(t, pair[0].RequestHash(), pair[1].RequestHash())
		})
	}
}

func TestConfigOverridesDispatch(t *testing.T) {
	overrides := protocol.ConfigOverrides{Broadcast: new(true), NotNull: new(false)}

	require.NotNil(t, overrides.Dispatch(specs.DispatchBroadcast))
	assert.True(t, *overrides.Dispatch(specs.DispatchBroadcast))
	require.NotNil(t, overrides.Dispatch(specs.DispatchNotNull))
	assert.False(t, *overrides.Dispatch(specs.DispatchNotNull))
	assert.Nil(t, overrides.Dispatch(specs.DispatchMaximumValue))
	assert.Nil(t, overrides.Dispatch(specs.DispatchDefault))
}
