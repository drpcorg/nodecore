package flow

import (
	"context"
	"testing"

	"github.com/drpcorg/nodecore/internal/config"
	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/quorum"
	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/nodecore/pkg/test_utils/mocks"
	"github.com/drpcorg/nodecore/pkg/test_utils/specs_utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCreateRequestProcessorUsesFanoutForDispatchMethods(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	exec := &GenericExecutionFlow{
		chain: chains.ETHEREUM,
		appConfig: &config.AppConfig{UpstreamConfig: &config.UpstreamConfig{
			IntegrityConfig: &config.IntegrityConfig{},
			ChainDefaults: map[string]*config.ChainDefaults{
				chains.ETHEREUM.String(): {Dispatch: &config.DispatchOptions{Broadcast: new(true)}},
			},
		}},
	}
	request := protocol.NewUpstreamJsonRpcRequest("1", protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: "eth_sendRawTransaction"}, false, "eth")

	processor := exec.createRequestProcessor(request)

	assert.IsType(t, &FanoutRequestProcessor{}, processor)
}

func TestCreateRequestProcessorUsesFanoutForMaximumValueDispatchMethods(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	exec := &GenericExecutionFlow{
		chain: chains.ETHEREUM,
		appConfig: &config.AppConfig{UpstreamConfig: &config.UpstreamConfig{
			IntegrityConfig: &config.IntegrityConfig{},
			ChainDefaults: map[string]*config.ChainDefaults{
				chains.ETHEREUM.String(): {Dispatch: &config.DispatchOptions{MaximumValue: new(true)}},
			},
		}},
	}
	request := protocol.NewUpstreamJsonRpcRequest("1", protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: "eth_getTransactionCount"}, false, "eth")

	processor := exec.createRequestProcessor(request)

	assert.IsType(t, &FanoutRequestProcessor{}, processor)
}

func TestCreateRequestProcessorKeepsUnaryForFanoutDispatchDisabled(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	exec := &GenericExecutionFlow{
		chain: chains.ETHEREUM,
		appConfig: &config.AppConfig{UpstreamConfig: &config.UpstreamConfig{
			IntegrityConfig: &config.IntegrityConfig{},
			Mode:            config.DefaultMode,
		}},
	}
	request := protocol.NewUpstreamJsonRpcRequest("1", protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: "eth_sendRawTransaction"}, false, "eth")

	processor := exec.createRequestProcessor(request)

	cacheProc, ok := processor.(*CacheRequestProcessor)
	require.True(t, ok)
	assert.IsType(t, &UnaryRequestProcessor{}, cacheProc.delegate)
}

func TestCreateStrategyRejectsQuorumForDispatchMethods(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	upSupervisor := mocks.NewUpstreamSupervisorMock()
	upSupervisor.On("GetChainSupervisor", chains.ETHEREUM).Return(nil).Once()
	exec := &GenericExecutionFlow{
		chain:              chains.ETHEREUM,
		upstreamSupervisor: upSupervisor,
	}
	request := protocol.NewUpstreamJsonRpcRequest("1", protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: "eth_sendRawTransaction"}, false, "eth")
	ctx := quorum.WithParams(context.Background(), quorum.Params{Quorum: 2, QuorumOf: 3})

	strategy := exec.createStrategy(ctx, request)
	_, err := strategy.SelectUpstream(request)

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "dispatch methods")
}

func TestCreateRequestProcessorKeepsUnaryForDefaultMethods(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	exec := &GenericExecutionFlow{
		chain:     chains.ETHEREUM,
		appConfig: &config.AppConfig{UpstreamConfig: &config.UpstreamConfig{IntegrityConfig: &config.IntegrityConfig{}}},
	}
	request := protocol.NewUpstreamJsonRpcRequest("1", protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: "eth_call"}, false, "eth")

	processor := exec.createRequestProcessor(request)

	cacheProc, ok := processor.(*CacheRequestProcessor)
	require.True(t, ok)
	assert.IsType(t, &UnaryRequestProcessor{}, cacheProc.delegate)
}

func TestCreateRequestProcessorKeepsUnaryForNotNullDispatchDisabled(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	exec := &GenericExecutionFlow{
		chain: chains.ETHEREUM,
		appConfig: &config.AppConfig{UpstreamConfig: &config.UpstreamConfig{
			IntegrityConfig: &config.IntegrityConfig{},
			Mode:            config.DefaultMode,
		}},
	}
	request := protocol.NewUpstreamJsonRpcRequest("1", protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: "eth_getTransactionByHash"}, false, "eth")

	processor := exec.createRequestProcessor(request)

	cacheProc, ok := processor.(*CacheRequestProcessor)
	require.True(t, ok)
	assert.IsType(t, &UnaryRequestProcessor{}, cacheProc.delegate)
}

func TestCreateRequestProcessorUsesNotNullWhenEnabled(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	exec := &GenericExecutionFlow{
		chain: chains.ETHEREUM,
		appConfig: &config.AppConfig{UpstreamConfig: &config.UpstreamConfig{
			IntegrityConfig: &config.IntegrityConfig{},
			ChainDefaults: map[string]*config.ChainDefaults{
				chains.ETHEREUM.String(): {Dispatch: &config.DispatchOptions{NotNull: new(true)}},
			},
		}},
	}
	request := protocol.NewUpstreamJsonRpcRequest("1", protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: "eth_getTransactionByHash"}, false, "eth")

	processor := exec.createRequestProcessor(request)

	cacheProc, ok := processor.(*CacheRequestProcessor)
	require.True(t, ok)
	assert.IsType(t, &NotNullRequestProcessor{}, cacheProc.delegate)
}

func dispatchExec(mode config.UpstreamMode) *GenericExecutionFlow {
	specs_utils.LoadMethodSpecs()
	return &GenericExecutionFlow{
		chain: chains.ETHEREUM,
		appConfig: &config.AppConfig{UpstreamConfig: &config.UpstreamConfig{
			IntegrityConfig: &config.IntegrityConfig{},
			Mode:            mode,
		}},
	}
}

func dispatchRequest(method string) protocol.RequestHolder {
	return protocol.NewUpstreamJsonRpcRequest("1", protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: method}, false, "eth")
}

func dispatchRequestWith(method string, overrides protocol.ConfigOverrides) protocol.RequestHolder {
	request := dispatchRequest(method)
	request.RequestOptions().SetConfigOverrides(overrides)
	return request
}

// default mode has every policy off: the override switches one on
func TestCreateRequestProcessorDispatchOverrideForcesOn(t *testing.T) {
	exec := dispatchExec(config.DefaultMode)

	broadcast := dispatchRequestWith("eth_sendRawTransaction", protocol.ConfigOverrides{Broadcast: new(true)})
	assert.IsType(t, &FanoutRequestProcessor{}, exec.createRequestProcessor(broadcast))

	maximumValue := dispatchRequestWith("eth_getTransactionCount", protocol.ConfigOverrides{MaximumValue: new(true)})
	assert.IsType(t, &FanoutRequestProcessor{}, exec.createRequestProcessor(maximumValue))

	notNull := dispatchRequestWith("eth_getTransactionByHash", protocol.ConfigOverrides{NotNull: new(true)})
	cacheProc, ok := exec.createRequestProcessor(notNull).(*CacheRequestProcessor)
	require.True(t, ok)
	assert.IsType(t, &NotNullRequestProcessor{}, cacheProc.delegate)
}

// strict mode has every policy on: the override switches one off
func TestCreateRequestProcessorDispatchOverrideForcesOff(t *testing.T) {
	for method, overrides := range map[string]protocol.ConfigOverrides{
		"eth_sendRawTransaction":   {Broadcast: new(false)},
		"eth_getTransactionCount":  {MaximumValue: new(false)},
		"eth_getTransactionByHash": {NotNull: new(false)},
	} {
		exec := dispatchExec(config.StrictMode)
		cacheProc, ok := exec.createRequestProcessor(dispatchRequestWith(method, overrides)).(*CacheRequestProcessor)
		require.True(t, ok, method)
		assert.IsType(t, &UnaryRequestProcessor{}, cacheProc.delegate, method)
	}
}

// each policy reads its own field only
func TestCreateRequestProcessorDispatchOverrideIsPerPolicy(t *testing.T) {
	exec := dispatchExec(config.DefaultMode)
	request := dispatchRequestWith("eth_getTransactionCount", protocol.ConfigOverrides{Broadcast: new(true)})

	cacheProc, ok := exec.createRequestProcessor(request).(*CacheRequestProcessor)
	require.True(t, ok)
	assert.IsType(t, &UnaryRequestProcessor{}, cacheProc.delegate)
}

// a method without a dispatch policy ignores the fields
func TestCreateRequestProcessorDispatchOverrideIgnoredWithoutPolicy(t *testing.T) {
	exec := dispatchExec(config.DefaultMode)
	request := dispatchRequestWith("eth_call", protocol.ConfigOverrides{Broadcast: new(true), MaximumValue: new(true), NotNull: new(true)})

	cacheProc, ok := exec.createRequestProcessor(request).(*CacheRequestProcessor)
	require.True(t, ok)
	assert.IsType(t, &UnaryRequestProcessor{}, cacheProc.delegate)
}

func TestCreateRequestProcessorSkipCacheLeavesProcessorsUnwrapped(t *testing.T) {
	skipCache := protocol.ConfigOverrides{SkipCache: true}

	plain := dispatchExec(config.DefaultMode)
	assert.IsType(t, &UnaryRequestProcessor{}, plain.createRequestProcessor(dispatchRequestWith("eth_call", skipCache)))
	// a dispatch method whose policy is off
	assert.IsType(t, &UnaryRequestProcessor{}, plain.createRequestProcessor(dispatchRequestWith("eth_getTransactionByHash", skipCache)))

	notNull := dispatchExec(config.StrictMode)
	assert.IsType(t, &NotNullRequestProcessor{}, notNull.createRequestProcessor(dispatchRequestWith("eth_getTransactionByHash", skipCache)))
}

// integrity is not overridable and was never cache-wrapped
func TestCreateRequestProcessorSkipCacheKeepsIntegrity(t *testing.T) {
	exec := dispatchExec(config.DefaultMode)
	exec.appConfig.UpstreamConfig.IntegrityConfig.Enabled = true

	assert.IsType(t, &IntegrityRequestProcessor{}, exec.createRequestProcessor(dispatchRequestWith("eth_blockNumber", protocol.ConfigOverrides{SkipCache: true})))
}

func TestCreateRequestProcessorLocalMethods(t *testing.T) {
	exec := dispatchExec(config.DefaultMode)

	for _, method := range []string{"eth_chainId", "net_peerCount", "eth_syncing", "web3_sha3", "eth_unsubscribe"} {
		assert.IsType(t, &LocalRequestProcessor{}, exec.createRequestProcessor(dispatchRequest(method)), method)
	}
	// rpc_modules is local for dproxy, nodecore has no handler and forwards it
	cacheProc, ok := exec.createRequestProcessor(dispatchRequest("rpc_modules")).(*CacheRequestProcessor)
	require.True(t, ok)
	assert.IsType(t, &UnaryRequestProcessor{}, cacheProc.delegate)
}
