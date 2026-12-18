package flow_test

import (
	"bytes"
	"context"
	"fmt"
	"testing"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams/flow"
	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/nodecore/pkg/test_utils/specs_utils"
	specs "github.com/drpcorg/public/pkg/methods"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocalRequestProcessorNoLocalHandlerError(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	tests := []struct {
		name   string
		method string
		errMsg string
	}{
		{
			name:   "no local method",
			method: "eth_blockNumber",
			errMsg: "method 'eth_blockNumber' is not local",
		},
		{
			name:   "no local handler",
			method: "eth_unsubscribe",
			errMsg: "there is no local handler for method 'eth_unsubscribe'",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(te *testing.T) {

			processor := flow.NewLocalRequestProcessor(chains.ETHEREUM, nil)
			ctx := context.Background()
			jsonBody := protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: test.method}
			request := protocol.NewUpstreamJsonRpcRequest("223", jsonBody, false, "eth")

			response := processor.ProcessRequest(ctx, nil, request)

			assert.IsType(t, &flow.UnaryResponse{}, response)

			unaryRespWrapper := response.(*flow.UnaryResponse).ResponseWrapper

			assert.Equal(t, flow.NoUpstream, unaryRespWrapper.UpstreamId)
			assert.Equal(t, "223", unaryRespWrapper.RequestId)
			assert.True(t, unaryRespWrapper.Response.HasError())
			assert.False(t, unaryRespWrapper.Response.HasStream())
			assert.ErrorContains(t, unaryRespWrapper.Response.GetError(), test.errMsg)
		})
	}
}

func TestLocalRequestProcessorChainIdAndNetVersion(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	tests := []struct {
		name   string
		method string
		result []byte
	}{
		{
			name:   "chainId",
			method: specs.EthChainId,
			result: []byte(`"0x1"`),
		},
		{
			name:   "chainId",
			method: specs.NetVersion,
			result: []byte(`"1"`),
		},
	}

	for _, test := range tests {
		for _, wsContext := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/ws=%t", test.name, wsContext), func(te *testing.T) {
				var subCtx flow.SubCtx
				if wsContext {
					subCtx = flow.NewSubCtx(chains.ETHEREUM)
				}
				processor := flow.NewLocalRequestProcessor(chains.ETHEREUM, subCtx)
				ctx := context.Background()
				jsonBody := protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: test.method}
				request := protocol.NewUpstreamJsonRpcRequest("223", jsonBody, false, "eth")

				response := processor.ProcessRequest(ctx, nil, request)

				assert.IsType(t, &flow.UnaryResponse{}, response)

				unaryRespWrapper := response.(*flow.UnaryResponse).ResponseWrapper

				assert.Equal(t, flow.NoUpstream, unaryRespWrapper.UpstreamId)
				assert.Equal(t, "223", unaryRespWrapper.RequestId)
				assert.False(t, unaryRespWrapper.Response.HasError())
				assert.False(t, unaryRespWrapper.Response.HasStream())
				assert.Nil(t, unaryRespWrapper.Response.GetError())
				assert.True(t, bytes.Equal(test.result, unaryRespWrapper.Response.ResponseResult()))
			})
		}
	}
}

// On a cosmos chain with an EVM module the locally served eth_chainId and
// net_version are the EVM ids, not the cosmos network name.
func TestLocalRequestProcessorChainIdAndNetVersionOnACosmosEvmChain(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	tests := []struct {
		method string
		result []byte
	}{
		{method: specs.EthChainId, result: []byte(`"0x59f"`)},
		{method: specs.NetVersion, result: []byte(`"888"`)},
	}

	for _, test := range tests {
		t.Run(test.method, func(t *testing.T) {
			processor := flow.NewLocalRequestProcessor(chains.INJECTIVE_TESTNET, nil)
			jsonBody := protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: test.method}
			request := protocol.NewUpstreamJsonRpcRequest("223", jsonBody, false, "cosmos-evm")

			response := processor.ProcessRequest(context.Background(), nil, request)

			unaryRespWrapper := response.(*flow.UnaryResponse).ResponseWrapper
			assert.Nil(t, unaryRespWrapper.Response.GetError())
			assert.Equal(t, string(test.result), string(unaryRespWrapper.Response.ResponseResult()))
		})
	}
}

func processLocal(chain chains.Chain, spec, method, params string, ws bool) *protocol.ResponseHolderWrapper {
	var subCtx flow.SubCtx
	if ws {
		subCtx = flow.NewSubCtx(chain)
	}
	body := protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: method}
	if params != "" {
		body.Params = []byte(params)
	}
	request := protocol.NewUpstreamJsonRpcRequest("223", body, false, spec)
	response := flow.NewLocalRequestProcessor(chain, subCtx).ProcessRequest(context.Background(), nil, request)
	return response.(*flow.UnaryResponse).ResponseWrapper
}

// Static results come from the spec and win over the websocket unsubscribe path.
func TestLocalRequestProcessorStaticResults(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	tests := []struct {
		chain        chains.Chain
		spec, method string
		result       string
	}{
		{chains.ETHEREUM, "eth", "net_peerCount", `"0x2a"`},
		{chains.ETHEREUM, "eth", "net_listening", `true`},
		{chains.ETHEREUM, "eth", "web3_clientVersion", `"Geth/v10.0.0/drpc"`},
		{chains.ETHEREUM, "eth", "eth_syncing", `false`},
		{chains.ETHEREUM, "eth", "eth_accounts", `[]`},
		{chains.COSMOS_HUB, "cosmos", "health", `"{}"`},
		{chains.STARKNET, "starknet", "starknet_chainId", `"0x534e5f4d41494e"`},
	}
	for _, test := range tests {
		for _, ws := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/ws=%t", test.method, ws), func(t *testing.T) {
				wrapper := processLocal(test.chain, test.spec, test.method, "", ws)

				assert.Equal(t, flow.NoUpstream, wrapper.UpstreamId)
				assert.Nil(t, wrapper.Response.GetError())
				assert.Equal(t, test.result, string(wrapper.Response.ResponseResult()))
			})
		}
	}
}

func TestLocalRequestProcessorWeb3Sha3(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	wrapper := processLocal(chains.ETHEREUM, "eth", "web3_sha3", `["0x68656c6c6f20776f726c64"]`, false)
	assert.Nil(t, wrapper.Response.GetError())
	assert.Equal(t, `"0x47173285a8d7341e5e972fc677286384f802f8ef42a5ec5f03bbfa254cb01fad"`, string(wrapper.Response.ResponseResult()))

	for _, ws := range []bool{false, true} {
		for _, params := range []string{`["hello"]`, `[]`, `[1]`, `["0x12","extra"]`, `{"0":"0x12"}`, `null`, ""} {
			wrapper := processLocal(chains.ETHEREUM, "eth", "web3_sha3", params, ws)
			require.NotNil(t, wrapper.Response.GetError(), params)
			assert.Equal(t, protocol.InvalidParams, wrapper.Response.GetError().Code, params)
		}
	}
}

// A handler nodecore lacks is an error here, never an unsubscribe; the flow forwards such methods.
func TestLocalRequestProcessorUnknownHandler(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	for _, ws := range []bool{false, true} {
		wrapper := processLocal(chains.ETHEREUM, "eth", "rpc_modules", `["sub-id"]`, ws)
		assert.True(t, wrapper.Response.HasError())
		assert.ErrorContains(t, wrapper.Response.GetError(), "there is no local handler for method 'rpc_modules'")
	}
}
