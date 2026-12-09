package emerald

import (
	"context"
	"testing"
	"time"

	"github.com/drpcorg/nodecore/internal/config"
	"github.com/drpcorg/nodecore/internal/dimensions"
	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/rating"
	"github.com/drpcorg/nodecore/internal/server/server_ctx"
	"github.com/drpcorg/nodecore/internal/signature"
	"github.com/drpcorg/nodecore/internal/upstreams/flow"
	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/nodecore/pkg/test_utils"
	"github.com/drpcorg/nodecore/pkg/test_utils/mocks"
	"github.com/drpcorg/nodecore/pkg/test_utils/specs_utils"
	"github.com/drpcorg/public/pkg/dshackle"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestMapConfigOverrides(t *testing.T) {
	tests := []struct {
		name      string
		overrides *dshackle.ConfigOverrides
		expected  protocol.ConfigOverrides
	}{
		{name: "nil message", overrides: nil, expected: protocol.ConfigOverrides{}},
		{name: "empty message", overrides: &dshackle.ConfigOverrides{}, expected: protocol.ConfigOverrides{}},
		{
			name:      "base",
			overrides: &dshackle.ConfigOverrides{BalancingStrategy: dshackle.BalancingStrategy_BALANCING_STRATEGY_BASE},
			expected:  protocol.ConfigOverrides{BalancingStrategy: config.BaseBalancingStrategy},
		},
		{
			name:      "rating",
			overrides: &dshackle.ConfigOverrides{BalancingStrategy: dshackle.BalancingStrategy_BALANCING_STRATEGY_RATING},
			expected:  protocol.ConfigOverrides{BalancingStrategy: config.RatingBalancingStrategy},
		},
		{
			name:      "unknown strategy number",
			overrides: &dshackle.ConfigOverrides{BalancingStrategy: dshackle.BalancingStrategy(99)},
			expected:  protocol.ConfigOverrides{},
		},
		{
			name:      "label balancing off",
			overrides: &dshackle.ConfigOverrides{LabelBalancing: new(false)},
			expected:  protocol.ConfigOverrides{SkipLabelBalancing: true},
		},
		{
			name:      "label balancing true is a no-op",
			overrides: &dshackle.ConfigOverrides{LabelBalancing: new(true)},
			expected:  protocol.ConfigOverrides{},
		},
		{
			name:      "cache off",
			overrides: &dshackle.ConfigOverrides{Cache: new(false)},
			expected:  protocol.ConfigOverrides{SkipCache: true},
		},
		{
			name:      "cache true is a no-op",
			overrides: &dshackle.ConfigOverrides{Cache: new(true)},
			expected:  protocol.ConfigOverrides{},
		},
		{
			name:      "empty dispatch",
			overrides: &dshackle.ConfigOverrides{Dispatch: &dshackle.DispatchOverrides{}},
			expected:  protocol.ConfigOverrides{},
		},
		{
			name:      "dispatch keeps false as false",
			overrides: &dshackle.ConfigOverrides{Dispatch: &dshackle.DispatchOverrides{Broadcast: new(true), MaximumValue: new(false)}},
			expected:  protocol.ConfigOverrides{Broadcast: new(true), MaximumValue: new(false)},
		},
		{
			name:      "not-null alone",
			overrides: &dshackle.ConfigOverrides{Dispatch: &dshackle.DispatchOverrides{NotNull: new(false)}},
			expected:  protocol.ConfigOverrides{NotNull: new(false)},
		},
		{
			name: "everything at once",
			overrides: &dshackle.ConfigOverrides{
				BalancingStrategy: dshackle.BalancingStrategy_BALANCING_STRATEGY_BASE,
				LabelBalancing:    new(false),
				Cache:             new(false),
				Dispatch:          &dshackle.DispatchOverrides{Broadcast: new(true), MaximumValue: new(true), NotNull: new(true)},
			},
			expected: protocol.ConfigOverrides{
				BalancingStrategy:  config.BaseBalancingStrategy,
				SkipLabelBalancing: true,
				SkipCache:          true,
				Broadcast:          new(true),
				MaximumValue:       new(true),
				NotNull:            new(true),
			},
		},
		{
			name:      "empty failsafe",
			overrides: &dshackle.ConfigOverrides{Failsafe: &dshackle.FailsafeOverrides{}},
			expected:  protocol.ConfigOverrides{},
		},
		{
			name:      "retry off",
			overrides: &dshackle.ConfigOverrides{Failsafe: &dshackle.FailsafeOverrides{Retry: new(false)}},
			expected:  protocol.ConfigOverrides{SkipRetry: true},
		},
		{
			name:      "hedge off",
			overrides: &dshackle.ConfigOverrides{Failsafe: &dshackle.FailsafeOverrides{Hedge: new(false)}},
			expected:  protocol.ConfigOverrides{SkipHedge: true},
		},
		{
			name:      "upstream retry off",
			overrides: &dshackle.ConfigOverrides{Failsafe: &dshackle.FailsafeOverrides{UpstreamRetry: new(false)}},
			expected:  protocol.ConfigOverrides{SkipUpstreamRetry: true},
		},
		{
			name: "failsafe true is a no-op",
			overrides: &dshackle.ConfigOverrides{
				Failsafe: &dshackle.FailsafeOverrides{Retry: new(true), Hedge: new(true), UpstreamRetry: new(true)},
			},
			expected: protocol.ConfigOverrides{},
		},
		{
			name: "failsafe all off, with the cache",
			overrides: &dshackle.ConfigOverrides{
				Cache:    new(false),
				Failsafe: &dshackle.FailsafeOverrides{Retry: new(false), Hedge: new(false), UpstreamRetry: new(false)},
			},
			expected: protocol.ConfigOverrides{SkipCache: true, SkipRetry: true, SkipHedge: true, SkipUpstreamRetry: true},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.expected, mapConfigOverrides(test.overrides))
		})
	}
}

// nativeCallWithCache runs one eth_getBalance item through NativeCall on a
// chain that has no upstream, so the only possible answers are the cache's
// and "no available upstreams".
func nativeCallWithCache(t *testing.T, cacheProcessor *mocks.CacheProcessorMock, overrides *dshackle.ConfigOverrides) *dshackle.NativeCallReplyItem {
	t.Helper()
	specs_utils.LoadMethodSpecs()

	upSupervisor := mocks.NewUpstreamSupervisorMock()
	upSupervisor.On("GetChainSupervisor", chains.ETHEREUM).Return(test_utils.CreateChainSupervisor())
	upSupervisor.On("GetExecutor").Return(test_utils.CreateExecutor())
	registry := rating.NewRatingRegistry(upSupervisor, nil, &config.ScorePolicyConfig{
		CalculationFunctionName: config.DefaultLatencyPolicyFuncName,
		CalculationInterval:     1 * time.Minute,
	})
	appCtx := &server_ctx.ApplicationServerContext{
		UpstreamSupervisor: upSupervisor,
		CacheProcessor:     cacheProcessor,
		Registry:           registry,
		AppConfig:          &config.AppConfig{UpstreamConfig: &config.UpstreamConfig{IntegrityConfig: &config.IntegrityConfig{}}},
		DimensionTracker:   dimensions.NewGenericDimensionTracker(),
	}
	service := NewGrpcBlockchainService(appCtx, nil, signature.NewDisabledSigner())
	stream := &testNativeCallStream{ctx: context.Background()}

	err := service.NativeCall(&dshackle.NativeCallRequest{
		Chain: dshackle.ChainRef_CHAIN_ETHEREUM__MAINNET,
		Items: []*dshackle.NativeCallItem{{
			Id:     7,
			Method: "eth_getBalance",
			Data:   &dshackle.NativeCallItem_Payload{Payload: []byte(`["0x0000000000000000000000000000000000000000","0x10"]`)},
		}},
		ConfigOverrides: overrides,
	}, stream)

	require.NoError(t, err)
	require.Len(t, stream.sent, 1)
	return stream.sent[0]
}

func TestNativeCallAnswersFromCacheWithoutOverrides(t *testing.T) {
	cacheProcessor := mocks.NewCacheProcessorMock()
	cacheProcessor.On("Receive", mock.Anything, mock.Anything, mock.Anything).Return([]byte(`"0x1"`), true)

	reply := nativeCallWithCache(t, cacheProcessor, nil)

	assert.True(t, reply.GetSucceed())
	assert.Equal(t, `"0x1"`, string(reply.GetPayload()))
	assert.Equal(t, flow.NoUpstream, reply.GetUpstreamId())
}

// the cache holds an answer, but a request that switched the cache off for
// itself must go to the upstreams - and this chain has none
func TestNativeCallAppliesConfigOverrides(t *testing.T) {
	cacheProcessor := mocks.NewCacheProcessorMock()
	cacheProcessor.On("Receive", mock.Anything, mock.Anything, mock.Anything).Return([]byte(`"0x1"`), true)

	reply := nativeCallWithCache(t, cacheProcessor, &dshackle.ConfigOverrides{Cache: new(false)})

	assert.False(t, reply.GetSucceed())
	assert.Equal(t, int32(protocol.NoAvailableUpstreams), reply.GetItemErrorCode())
	cacheProcessor.AssertNotCalled(t, "Receive", mock.Anything, mock.Anything, mock.Anything)
}

func TestBuildNativeCallRequestsSetsOverridesOnEveryRequest(t *testing.T) {
	specs_utils.LoadMethodSpecs()
	service := NewGrpcBlockchainService(&server_ctx.ApplicationServerContext{}, nil, signature.NewDisabledSigner())
	configuredChain := chains.GetChainByGrpcId(int(dshackle.ChainRef_CHAIN_ETHEREUM__MAINNET))
	nativeCall := func(overrides *dshackle.ConfigOverrides) *dshackle.NativeCallRequest {
		return &dshackle.NativeCallRequest{
			Chain: dshackle.ChainRef_CHAIN_ETHEREUM__MAINNET,
			Items: []*dshackle.NativeCallItem{
				{Id: 1, Method: "eth_blockNumber", Data: &dshackle.NativeCallItem_Payload{Payload: []byte(`[]`)}},
				{Id: 2, Method: "eth_getBalance", Data: &dshackle.NativeCallItem_Payload{Payload: []byte(`["0x0000000000000000000000000000000000000000","0x10"]`)}},
			},
			ConfigOverrides: overrides,
		}
	}

	overridden, _, failures := service.buildNativeCallRequests(configuredChain, nativeCall(&dshackle.ConfigOverrides{Cache: new(false), LabelBalancing: new(false)}))

	require.Empty(t, failures)
	require.Len(t, overridden, 2)
	for _, request := range overridden {
		assert.Equal(t, protocol.ConfigOverrides{SkipCache: true, SkipLabelBalancing: true}, request.RequestOptions().ConfigOverrides(), request.Method())
	}

	configured, _, failures := service.buildNativeCallRequests(configuredChain, nativeCall(nil))

	require.Empty(t, failures)
	require.Len(t, configured, 2)
	for _, request := range configured {
		assert.Equal(t, protocol.ConfigOverrides{}, request.RequestOptions().ConfigOverrides(), request.Method())
	}
}
