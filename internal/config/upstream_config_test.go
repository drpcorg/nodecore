package config_test

import (
	"testing"
	"time"

	"github.com/drpcorg/nodecore/internal/config"
	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/public/pkg/methods"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNoSupportedChainDefaultsThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/not-supported-chain-defaults.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during chain defaults validation, cause: not supported chain no-chain")
}

func TestNoUpstreamIdThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/no-upstream-id.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during upstream validation, cause: no upstream id under index 1")
}

func TestDuplicateIdsThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/duplicate-ids.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during upstream validation, cause: upstream with id 'another' already exists")
}

func TestNoSupportedUpstreamChainThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/not-supported-up-chain.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during upstream 'eth-upstream' validation, cause: not supported chain 'wrong'")
}

func TestInvalidHeadConnectorThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/invalid-head-connector.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during upstream 'eth-upstream' validation, cause: invalid head connector")
}

func TestNoConnectorsThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/no-connectors.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during upstream 'eth-upstream' validation, cause: there must be at least one upstream connector")
}

func TestWrongHeadConnectorError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/wrong-head-connector-type.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "there is no 'json-rpc' connector for head")
}

func TestDuplicateConnectorsThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/duplicate-connectors.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during upstream 'eth-upstream' validation, cause: there can be only one connector of type 'json-rpc'")
}

func TestInvalidConnectorTypeThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/invalid-connector-type.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during upstream 'eth-upstream' validation, cause: invalid connector type - 'wrong-type'")
}

func TestNoConnectorUrlThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/no-url.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during upstream 'eth-upstream' validation, cause: url must be specified for connector 'rest'")
}

func TestSetDefaultPollInterval(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/default-poll-interval.yaml")
	appConfig, err := config.NewAppConfig()
	require.NoError(t, err)

	expected := &config.Upstream{
		Id: "eth-upstream",
		Methods: &config.MethodsConfig{
			BanDuration: 5 * time.Minute,
		},
		HeadConnector:  specs.JsonRpcConnector.String(),
		HeadMode:       config.HeadModeSubscribe,
		HeadThrottle:   headThrottleOff(),
		PollInterval:   1 * time.Minute,
		ChainName:      "ethereum",
		FailsafeConfig: &config.FailsafeConfig{},
		Connectors: []*config.ApiConnectorConfig{
			{
				Type:     specs.JsonRpcConnector.String(),
				Url:      "https://test.com",
				Settings: defaultHttpSettings(),
			},
			{
				Type: specs.WebsocketConnector.String(),
				Url:  "wss://test.com",
			},
		},
		Options: &chains.Options{
			InternalTimeout:                       5 * time.Second,
			ValidationInterval:                    30 * time.Second,
			DisableValidation:                     new(false),
			DisableSettingsValidation:             new(false),
			DisableChainValidation:                new(false),
			DisableHealthValidation:               new(false),
			DisableLowerBoundsDetection:           new(true),
			DisableSafeBlockDetection:             new(true),
			DisableFinalizedBlockDetection:        new(false),
			DisableLabelsDetection:                new(true),
			DisableMethodsDetection:               new(true),
			DisableLogIndexValidation:             new(true),
			DisableErigonBugValidation:            new(true),
			DisableLivenessSubscriptionValidation: new(true),
			ValidateSyncing:                       new(false),
			ValidatePeers:                         new(false),
			MinPeers:                              1,
			ValidateCallLimit:                     new(false),
			CallLimitSize:                         1000000,
		},
	}

	assert.Equal(t, expected, appConfig.UpstreamConfig.Upstreams[0])
}

func TestSetDefaultJsonRpcHeadConnector(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/default-head-connector.yaml")
	appConfig, err := config.NewAppConfig()
	require.NoError(t, err)

	expected := &config.Upstream{
		Id:            "eth-upstream",
		HeadConnector: specs.JsonRpcConnector.String(),
		HeadMode:      config.HeadModeSubscribe,
		HeadThrottle:  headThrottleOff(),
		PollInterval:  1 * time.Minute,
		ChainName:     "tron",
		Methods: &config.MethodsConfig{
			BanDuration: 5 * time.Minute,
		},
		FailsafeConfig: &config.FailsafeConfig{},
		Connectors: []*config.ApiConnectorConfig{
			{
				Type:     specs.JsonRpcConnector.String(),
				Url:      "https://test.com",
				Settings: defaultHttpSettings(),
			},
			{
				Type:     specs.RestConnector.String(),
				Url:      "https://test.com",
				Settings: defaultHttpSettings(),
			},
		},
		Options: &chains.Options{
			InternalTimeout:                       5 * time.Second,
			ValidationInterval:                    30 * time.Second,
			DisableValidation:                     new(false),
			DisableSettingsValidation:             new(false),
			DisableChainValidation:                new(false),
			DisableHealthValidation:               new(false),
			DisableLowerBoundsDetection:           new(true),
			DisableSafeBlockDetection:             new(true),
			DisableFinalizedBlockDetection:        new(false),
			DisableLabelsDetection:                new(true),
			DisableMethodsDetection:               new(true),
			DisableLogIndexValidation:             new(true),
			DisableErigonBugValidation:            new(true),
			DisableLivenessSubscriptionValidation: new(true),
			ValidateSyncing:                       new(false),
			ValidatePeers:                         new(false),
			MinPeers:                              1,
			ValidateCallLimit:                     new(false),
			CallLimitSize:                         1000000,
		},
	}

	assert.Equal(t, expected, appConfig.UpstreamConfig.Upstreams[0])
}

func TestSetDefaultRestHeadConnector(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/default-rest-head-connector.yaml")
	appConfig, err := config.NewAppConfig()
	require.NoError(t, err)

	expected := &config.Upstream{
		Id:            "eth-upstream",
		HeadConnector: specs.RestConnector.String(),
		HeadMode:      config.HeadModeSubscribe,
		HeadThrottle:  headThrottleOff(),
		PollInterval:  1 * time.Minute,
		ChainName:     "injective",
		Methods: &config.MethodsConfig{
			BanDuration: 5 * time.Minute,
		},
		FailsafeConfig: &config.FailsafeConfig{},
		Connectors: []*config.ApiConnectorConfig{
			{
				Type: specs.WebsocketConnector.String(),
				Url:  "https://test.com",
			},
			{
				Type:     specs.RestConnector.String(),
				Url:      "https://test.com",
				Settings: defaultHttpSettings(),
			},
		},
		Options: &chains.Options{
			InternalTimeout:                       5 * time.Second,
			ValidationInterval:                    30 * time.Second,
			DisableValidation:                     new(false),
			DisableSettingsValidation:             new(false),
			DisableChainValidation:                new(false),
			DisableHealthValidation:               new(false),
			DisableLowerBoundsDetection:           new(true),
			DisableSafeBlockDetection:             new(true),
			DisableFinalizedBlockDetection:        new(false),
			DisableLabelsDetection:                new(true),
			DisableMethodsDetection:               new(true),
			DisableLogIndexValidation:             new(true),
			DisableErigonBugValidation:            new(true),
			DisableLivenessSubscriptionValidation: new(true),
			ValidateSyncing:                       new(false),
			ValidatePeers:                         new(false),
			MinPeers:                              1,
			ValidateCallLimit:                     new(false),
			CallLimitSize:                         1000000,
		},
	}

	assert.Equal(t, expected, appConfig.UpstreamConfig.Upstreams[0])
}

func TestSetStrictMode(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/strict-head-connector.yaml")
	appConfig, err := config.NewAppConfig()
	require.NoError(t, err)

	expectedOptions := &chains.Options{
		InternalTimeout:                       5 * time.Second,
		ValidationInterval:                    30 * time.Second,
		DisableValidation:                     new(false),
		DisableSettingsValidation:             new(false),
		DisableChainValidation:                new(false),
		DisableHealthValidation:               new(false),
		DisableLowerBoundsDetection:           new(false),
		DisableSafeBlockDetection:             new(false),
		DisableFinalizedBlockDetection:        new(false),
		DisableLabelsDetection:                new(false),
		DisableMethodsDetection:               new(false),
		DisableLogIndexValidation:             new(false),
		DisableErigonBugValidation:            new(false),
		DisableLivenessSubscriptionValidation: new(false),
		ValidateSyncing:                       new(true),
		ValidatePeers:                         new(true),
		MinPeers:                              1,
		ValidateCallLimit:                     new(true),
		CallLimitSize:                         1000000,
	}

	upstream := appConfig.UpstreamConfig.Upstreams[0]
	assert.Equal(t, expectedOptions, upstream.Options)
	assert.Equal(t, config.StrictMode, appConfig.UpstreamConfig.Mode)
	assert.Equal(t, specs.WebsocketConnector.String(), upstream.HeadConnector)
	assert.Equal(t, chains.GetChain("ethereum").Settings.ExpectedBlockTime, upstream.PollInterval)
}

func TestGetBestConnector(t *testing.T) {
	upstream := &config.Upstream{
		Connectors: []*config.ApiConnectorConfig{
			{
				Type: specs.RestConnector.String(),
			},
			{
				Type: specs.GrpcConnector.String(),
			},
			{
				Type: specs.JsonRpcConnector.String(),
			},
			{
				Type: specs.WebsocketConnector.String(),
			},
		},
	}

	assert.Equal(t, specs.JsonRpcConnector, upstream.GetBestConnector(config.DefaultMode))
	assert.Equal(t, specs.WebsocketConnector, upstream.GetBestConnector(config.StrictMode))
}

// rest-additional is a marker type for connectors that augment a chain
// with extra REST endpoints; it must NOT be picked as the upstream's
// "best" connector, otherwise routing would land on a connector that
// can't serve the bulk of methods.
func TestGetBestConnectorSkipsAdditionalConnectorType(t *testing.T) {
	upstream := &config.Upstream{
		Connectors: []*config.ApiConnectorConfig{
			{Type: specs.RestAdditional.String()},
			{Type: specs.JsonRpcConnector.String()},
			{Type: specs.WebsocketConnector.String()},
		},
	}

	assert.Equal(t, specs.JsonRpcConnector, upstream.GetBestConnector(config.DefaultMode),
		"default mode must pick the lowest plain-connector type and skip rest-additional")
	assert.Equal(t, specs.WebsocketConnector, upstream.GetBestConnector(config.StrictMode),
		"strict mode must pick the highest plain-connector type and skip rest-additional")
}

// When every configured connector is an additional type, there's nothing
// for the proxy to actually route through - GetBestConnector signals that
// by returning UnknownType.
func TestGetBestConnectorOnlyAdditionalReturnsUnknown(t *testing.T) {
	upstream := &config.Upstream{
		Connectors: []*config.ApiConnectorConfig{
			{Type: specs.RestAdditional.String()},
		},
	}

	assert.Equal(t, specs.UnknownType, upstream.GetBestConnector(config.DefaultMode),
		"no plain connectors -> no best connector to pick")
	assert.Equal(t, specs.UnknownType, upstream.GetBestConnector(config.StrictMode))
}

// An upstream that lists only a rest-additional connector has no usable
// transport for the chain's bulk methods - reject the config at load time
// rather than letting it deploy a half-broken upstream.
func TestOnlyRestAdditionalConnectorThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/only-rest-additional.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err,
		"additional api connector rest-additional can't be the only upstream connector",
		"single rest-additional connector must be rejected with a self-explanatory error")
}

// rest-indexer is a PLAIN connector type (a self-contained indexer API next
// to the node API, e.g. the TON v3 indexer) - unlike rest-additional it may
// be an upstream's only connector and then drives head duty.
func TestOnlyRestIndexerConnectorThenOk(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/ton-only-rest-indexer.yaml")
	cfg, err := config.NewAppConfig()
	assert.NoError(t, err, "an upstream may consist of a single rest-indexer connector")
	assert.Equal(t, specs.RestIndexer.String(), cfg.UpstreamConfig.Upstreams[0].HeadConnector,
		"the sole rest-indexer connector must default to head duty")
}

// rest-additional must never be chosen as the head connector - head
// probes go through this connector and the additional one only serves
// extra REST methods, not the chain-head poll surface.
func TestRestAdditionalHeadConnectorThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/rest-additional-head-connector.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err,
		"additional api connector type 'rest-additional' is forbidden for head connector",
		"head-connector pointing at rest-additional must be rejected")
}

// rest-additional alongside at least one plain connector is the
// supported shape (e.g. hyperliquid: eth json-rpc + extra POST endpoints).
// Confirm the validator accepts it instead of bouncing on the additional
// type alone.
func TestPlainPlusRestAdditionalConnectorThenSuccess(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/plain-plus-rest-additional.yaml")
	appConfig, err := config.NewAppConfig()
	require.NoError(t, err, "rest-additional next to a plain connector must be a valid config")

	upstream := appConfig.UpstreamConfig.Upstreams[0]
	require.Len(t, upstream.Connectors, 2)
	assert.Equal(t, specs.JsonRpcConnector.String(), upstream.HeadConnector,
		"head-connector defaults must pick the plain connector and skip rest-additional")
}

// grpc-additional is the gRPC twin of rest-additional: java-tron's solidity
// port next to the full-node port. Two gRPC connectors on one upstream must
// validate, the plain one must be the head connector and the upstream must
// advertise gRPC.
func TestGrpcPlusGrpcAdditionalConnectorsThenSuccess(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/tron-grpc-additional.yaml")
	appConfig, err := config.NewAppConfig()
	require.NoError(t, err)

	upstream := appConfig.UpstreamConfig.Upstreams[0]
	require.Len(t, upstream.Connectors, 2)
	assert.Equal(t, specs.GrpcConnector.String(), upstream.HeadConnector)
	assert.Equal(t, "true", upstream.Labels["has_grpc"])
}

func TestOnlyGrpcAdditionalConnectorThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/only-grpc-additional.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "additional api connector grpc-additional can't be the only upstream connector")
}

func TestGrpcAdditionalHeadConnectorThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/grpc-additional-head-connector.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "additional api connector type 'grpc-additional' is forbidden for head connector")
}

func TestOnionGrpcAdditionalConnectorThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/tor-onion-grpc-additional.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "onion endpoints are not supported for the 'grpc-additional' connector")
}

func TestDefaultMode(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/default-poll-interval.yaml")
	appConfig, err := config.NewAppConfig()
	require.NoError(t, err)

	expectedOptions := &chains.Options{
		InternalTimeout:                       5 * time.Second,
		ValidationInterval:                    30 * time.Second,
		DisableValidation:                     new(false),
		DisableSettingsValidation:             new(false),
		DisableChainValidation:                new(false),
		DisableHealthValidation:               new(false),
		DisableLowerBoundsDetection:           new(true),
		DisableSafeBlockDetection:             new(true),
		DisableFinalizedBlockDetection:        new(false),
		DisableLabelsDetection:                new(true),
		DisableMethodsDetection:               new(true),
		DisableLogIndexValidation:             new(true),
		DisableErigonBugValidation:            new(true),
		DisableLivenessSubscriptionValidation: new(true),
		ValidateSyncing:                       new(false),
		ValidatePeers:                         new(false),
		MinPeers:                              1,
		ValidateCallLimit:                     new(false),
		CallLimitSize:                         1000000,
	}

	upstream := appConfig.UpstreamConfig.Upstreams[0]
	assert.Equal(t, expectedOptions, upstream.Options)
	assert.Equal(t, config.DefaultMode, appConfig.UpstreamConfig.Mode)
	assert.Equal(t, 1*time.Minute, upstream.PollInterval)
	assert.Equal(t, specs.JsonRpcConnector.String(), upstream.HeadConnector)
}

func TestDefaultModeKeepsIntegrityEnabled(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/default-integrity-enabled.yaml")
	appConfig, err := config.NewAppConfig()
	require.NoError(t, err)

	require.NotNil(t, appConfig.UpstreamConfig.IntegrityConfig)
	assert.Equal(t, config.DefaultMode, appConfig.UpstreamConfig.Mode)
	assert.True(t, appConfig.UpstreamConfig.IntegrityConfig.Enabled)
}

func TestStrictModeDisablesIntegrity(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/strict-integrity-enabled.yaml")
	appConfig, err := config.NewAppConfig()
	require.NoError(t, err)

	require.NotNil(t, appConfig.UpstreamConfig.IntegrityConfig)
	assert.Equal(t, config.StrictMode, appConfig.UpstreamConfig.Mode)
	assert.False(t, appConfig.UpstreamConfig.IntegrityConfig.Enabled)
}

// defaultHttpSettings is what defaulting gives an HTTP connector that sets nothing, in every
// mode but provider.
func defaultHttpSettings() *config.ConnectorSettings {
	return &config.ConnectorSettings{
		Http: &config.HttpConnectorSettings{ResponseTimeout: new(config.DefaultResponseTimeout)},
	}
}

// defaultGrpcSettings is the same for a gRPC connector.
func defaultGrpcSettings() *config.ConnectorSettings {
	return &config.ConnectorSettings{
		Grpc: &config.GrpcConnectorSettings{ResponseTimeout: new(config.DefaultResponseTimeout)},
	}
}

func TestProviderModeUsesTheStrictProfile(t *testing.T) {
	load := func(path string) *config.AppConfig {
		t.Setenv(config.ConfigPathVar, path)
		appConfig, err := config.NewAppConfig()
		require.NoError(t, err)
		return appConfig
	}
	strict := load("configs/upstreams/strict-head-connector.yaml")
	provider := load("configs/upstreams/provider-head-connector.yaml")

	assert.Equal(t, config.ProviderMode, provider.UpstreamConfig.Mode)
	strictUp, providerUp := strict.UpstreamConfig.Upstreams[0], provider.UpstreamConfig.Upstreams[0]
	assert.NotEmpty(t, providerUp.HeadConnector)
	assert.Equal(t, strictUp.HeadConnector, providerUp.HeadConnector)
	assert.Equal(t, strictUp.Options, providerUp.Options)
	assert.Equal(t, strictUp.PollInterval, providerUp.PollInterval)
	assert.Equal(t, strictUp.HeadThrottle, providerUp.HeadThrottle)
	assert.Equal(t, strict.UpstreamConfig.IntegrityConfig, provider.UpstreamConfig.IntegrityConfig)
	assert.Equal(t, strict.UpstreamConfig.CompatibleClients, provider.UpstreamConfig.CompatibleClients)
	assert.Equal(t,
		strict.UpstreamConfig.GetDispatchOptions("ethereum"),
		provider.UpstreamConfig.GetDispatchOptions("ethereum"))
}

func TestInvalidUpstreamModeThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/invalid-mode.yaml")

	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "invalid upstream mode: wrong")
}

func TestSetChainsDefault(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/default-from-chains.yaml")
	appConfig, err := config.NewAppConfig()
	require.NoError(t, err)

	expected := &config.AppConfig{
		UpstreamConfig: &config.UpstreamConfig{
			ChainDefaults: map[string]*config.ChainDefaults{
				"ethereum": {
					PollInterval: 10 * time.Minute,
				},
			},
			Upstreams: []*config.Upstream{
				{
					Id: "eth-upstream",
					Methods: &config.MethodsConfig{
						BanDuration: 5 * time.Minute,
					},
					HeadConnector:  specs.JsonRpcConnector.String(),
					HeadMode:       config.HeadModeSubscribe,
					HeadThrottle:   headThrottleOff(),
					PollInterval:   10 * time.Minute,
					ChainName:      "ethereum",
					FailsafeConfig: &config.FailsafeConfig{},
					Connectors: []*config.ApiConnectorConfig{
						{
							Type:     specs.JsonRpcConnector.String(),
							Url:      "https://test.com",
							Settings: defaultHttpSettings(),
						},
					},
					Options: &chains.Options{
						InternalTimeout:                       5 * time.Second,
						ValidationInterval:                    30 * time.Second,
						DisableValidation:                     new(false),
						DisableSettingsValidation:             new(false),
						DisableChainValidation:                new(false),
						DisableHealthValidation:               new(false),
						DisableLowerBoundsDetection:           new(true),
						DisableSafeBlockDetection:             new(true),
						DisableFinalizedBlockDetection:        new(false),
						DisableLabelsDetection:                new(true),
						DisableMethodsDetection:               new(true),
						DisableLogIndexValidation:             new(true),
						DisableErigonBugValidation:            new(true),
						DisableLivenessSubscriptionValidation: new(true),
						ValidateSyncing:                       new(false),
						ValidatePeers:                         new(false),
						MinPeers:                              1,
						ValidateCallLimit:                     new(false),
						CallLimitSize:                         1000000,
					},
				},
			},
		},
	}

	assert.Equal(t, expected.UpstreamConfig.Upstreams[0], appConfig.UpstreamConfig.Upstreams[0])
	assert.Equal(t, expected.UpstreamConfig.ChainDefaults, appConfig.UpstreamConfig.ChainDefaults)
}

func TestScorePolicyConfigFilePath(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/score-policy-file-path.yaml")
	appCfg, err := config.NewAppConfig()

	expected := &config.ScorePolicyConfig{
		CalculationInterval:         10 * time.Second,
		CalculationFunctionFilePath: "configs/upstreams/func.ts",
	}

	assert.Nil(t, err)
	assert.Equal(t, expected, appCfg.UpstreamConfig.ScorePolicyConfig)
}

func TestScorePolicyConfigBothCalculationFuncAndFilePathThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/invalid-score-policy-both-params.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, `error during score policy config validation, cause: one setting must be specified - either 'calculation-function' or 'calculation-function-file-path'`)
}

func TestScorePolicyConfigInvalidIntervalThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/invalid-score-policy-interval.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during score policy config validation, cause: the calculation interval can't be less than 0")
}

func TestScorePolicyConfigNoSortFuncThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/no-score-policy-func.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during score policy config validation, cause: 'not-existed' default function doesn't exist")
}

func TestScorePolicyConfigTypoInScriptThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/invalid-score-policy-typo-sortUpstream.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, `error during score policy config validation, cause: couldn't read a ts script, Expected ";" but found "0"`)
}

func TestRetryConfigAttemptsLess1ThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/retry-config-attempts-less-1.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, `error during upstream 'eth-upstream' validation, cause: retry config validation error - the number of attempts can't be less than 1`)
}

func TestRetryConfigMaxDelaysIsZeroThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/retry-config-max-delay-0.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, `error during upstream 'eth-upstream' validation, cause: retry config validation error - the retry max delay can't be less than 0`)
}

func TestRetryConfigJitterIsZeroThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/retry-config-jitter-0.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, `error during upstream 'eth-upstream' validation, cause: retry config validation error - the retry jitter can't be 0`)
}

func TestRetryConfigDelayGreaterMaxDelayThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/retry-config-delay-greater-max-delay.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, `error during upstream 'eth-upstream' validation, cause: retry config validation error - the retry delay can't be greater than the retry max delay`)
}

func TestMethodsBanDurationNegativeThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/methods-ban-negative.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during upstream 'eth-upstream' validation, cause: the method ban duration can't be less than 0")
}

func TestMethodsEnableDisableOverlapThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/methods-enable-disable-overlap.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during upstream 'eth-upstream' validation, cause: the method 'eth_getBlockByNumber' must not be enabled and disabled at the same time")
}

func TestOnionEndpointNoTorProxyThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/tor-onion-no-proxy.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during upstream 'eth-upstream' validation, cause: tor proxy url is required for onion endpoints")
}

func TestInvalidConnectorUrlThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/invalid-connector-url.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "invalid url for connector 'rest' -")
}

func TestOnionEndpointWithTorProxyThenSuccess(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/tor-onion-with-proxy.yaml")
	appConfig, err := config.NewAppConfig()
	assert.NoError(t, err)
	assert.NotNil(t, appConfig)
	assert.Equal(t, "localhost:9050", appConfig.ServerConfig.TorUrl)
	assert.Equal(t, 1, len(appConfig.UpstreamConfig.Upstreams))
	assert.Equal(t, "eth-upstream", appConfig.UpstreamConfig.Upstreams[0].Id)
	assert.Equal(t, 2, len(appConfig.UpstreamConfig.Upstreams[0].Connectors))
}

func TestUpstreamOptionsInvalidInternalTimeoutThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/upstream-options-invalid-internal-timeout.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during upstream 'eth-upstream' validation, cause: internal timeout can't be less than 0")
}

func TestUpstreamOptionsInvalidValidationIntervalThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/upstream-options-invalid-validation-interval.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during upstream 'eth-upstream' validation, cause: validation interval can't be less than 0")
}

func TestUpstreamOptionsDefaultsFromChain(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/upstream-options-defaults-from-chain.yaml")
	appConfig, err := config.NewAppConfig()
	require.NoError(t, err)

	reqUp := appConfig.UpstreamConfig.Upstreams[0]
	require.NotNil(t, reqUp.Options)
	assert.Equal(t, 15*time.Second, reqUp.Options.InternalTimeout)
	assert.Equal(t, 1*time.Minute, reqUp.Options.ValidationInterval)
	assert.False(t, *reqUp.Options.DisableValidation)
	assert.False(t, *reqUp.Options.DisableSettingsValidation)
	assert.False(t, *reqUp.Options.DisableChainValidation)
}

func TestUpstreamOptionsOverrideFromUpstream(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/upstream-options-override-from-upstream.yaml")
	appConfig, err := config.NewAppConfig()
	require.NoError(t, err)

	reqUp := appConfig.UpstreamConfig.Upstreams[0]
	require.NotNil(t, reqUp.Options)
	assert.Equal(t, 2*time.Second, reqUp.Options.InternalTimeout)
	assert.Equal(t, 45*time.Second, reqUp.Options.ValidationInterval)
}

func TestUpstreamOptionsDisableFlagsRead(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/upstream-options-disable-flags.yaml")
	appConfig, err := config.NewAppConfig()
	require.NoError(t, err)

	reqUp := appConfig.UpstreamConfig.Upstreams[0]
	require.NotNil(t, reqUp.Options)
	assert.Equal(t, 5*time.Second, reqUp.Options.InternalTimeout)
	assert.Equal(t, 30*time.Second, reqUp.Options.ValidationInterval)
	assert.True(t, *reqUp.Options.DisableValidation)
	assert.True(t, *reqUp.Options.DisableSettingsValidation)
	assert.True(t, *reqUp.Options.DisableChainValidation)
}

func TestUpstreamOptionsAllDisableFlagsRead(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/upstream-options-all-disable-flags.yaml")
	appConfig, err := config.NewAppConfig()
	require.NoError(t, err)

	reqUp := appConfig.UpstreamConfig.Upstreams[0]
	require.NotNil(t, reqUp.Options)
	assert.Equal(t, 5*time.Second, reqUp.Options.InternalTimeout)
	assert.Equal(t, 30*time.Second, reqUp.Options.ValidationInterval)
	assert.True(t, *reqUp.Options.DisableValidation)
	assert.True(t, *reqUp.Options.DisableSettingsValidation)
	assert.True(t, *reqUp.Options.DisableChainValidation)
	assert.True(t, *reqUp.Options.DisableHealthValidation)
	assert.False(t, *reqUp.Options.DisableLowerBoundsDetection)
	assert.False(t, *reqUp.Options.DisableLabelsDetection)
}

func TestUpstreamOptionsDefaultsFromChainCommonOptions(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/upstream-options-defaults-from-chain-common.yaml")
	appConfig, err := config.NewAppConfig()
	require.NoError(t, err)

	reqUp := appConfig.UpstreamConfig.Upstreams[0]
	require.NotNil(t, reqUp.Options)
	assert.Equal(t, 15*time.Second, reqUp.Options.InternalTimeout)
	assert.Equal(t, time.Minute, reqUp.Options.ValidationInterval)
	assert.True(t, *reqUp.Options.DisableValidation)
	assert.True(t, *reqUp.Options.DisableSettingsValidation)
	assert.True(t, *reqUp.Options.DisableChainValidation)
	assert.True(t, *reqUp.Options.DisableHealthValidation)
	assert.False(t, *reqUp.Options.DisableLowerBoundsDetection)
	assert.False(t, *reqUp.Options.DisableLabelsDetection)
}

func TestUpstreamOptionsMergeWithChainsYaml(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/upstream-options-merge-with-chains-yaml.yaml")
	appConfig, err := config.NewAppConfig()
	require.NoError(t, err)

	reqUp := appConfig.UpstreamConfig.Upstreams[0]
	require.NotNil(t, reqUp.Options)
	assert.Equal(t, 15*time.Second, reqUp.Options.InternalTimeout)
	assert.Equal(t, 30*time.Second, reqUp.Options.ValidationInterval)
	assert.True(t, *reqUp.Options.ValidateSyncing)
	assert.False(t, *reqUp.Options.ValidatePeers)
	assert.True(t, *reqUp.Options.ValidateCallLimit)
	assert.Equal(t, int64(2500000), reqUp.Options.CallLimitSize)
}

func TestEmptyLabelKeyThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/empty-label-key.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during upstream 'eth-upstream' validation, cause: labels must not contain an empty key")
}

func TestEmptyLabelValueThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/empty-label-value.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during upstream 'eth-upstream' validation, cause: label 'archive' must have a non-empty value")
}

// the grpc connector dials directly (no SOCKS5 support), so an onion endpoint
// must be rejected at config time instead of failing at dial time
func TestOnionEndpointGrpcConnectorThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/tor-onion-grpc.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during upstream 'sui-upstream' validation, cause: onion endpoints are not supported for the 'grpc' connector")
}

func TestHeadModeDefaultsToSubscribe(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/default-head-connector.yaml")
	appConfig, err := config.NewAppConfig()
	require.NoError(t, err)

	assert.Equal(t, config.HeadModeSubscribe, appConfig.UpstreamConfig.Upstreams[0].HeadMode)
}

func TestHeadModePoll(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/head-mode-poll.yaml")
	appConfig, err := config.NewAppConfig()
	require.NoError(t, err)

	assert.Equal(t, config.HeadModePoll, appConfig.UpstreamConfig.Upstreams[0].HeadMode)
}

func TestInvalidHeadModeThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/invalid-head-mode.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during upstream 'sui-upstream' validation, cause: invalid head-mode 'sometimes', expected 'subscribe' or 'poll'")
}

// A connector with no settings block is given the budget the HTTP connector hard-coded before
// the setting existed.
func TestConnectorSettingsHttpResponseTimeoutDefaultsToSixtySeconds(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/upstream-options-disable-flags.yaml")
	appConfig, err := config.NewAppConfig()
	require.NoError(t, err)

	connector := appConfig.UpstreamConfig.Upstreams[0].Connectors[0]
	assert.Equal(t, defaultHttpSettings(), connector.Settings)
	assert.Equal(t, config.DefaultResponseTimeout, connector.ResponseTimeout())
	assert.Equal(t, 60*time.Second, config.DefaultResponseTimeout)
}

func TestConnectorSettingsHttpResponseTimeoutParsed(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/connector-settings-http-response-timeout.yaml")
	appConfig, err := config.NewAppConfig()
	require.NoError(t, err)

	connector := appConfig.UpstreamConfig.Upstreams[0].Connectors[0]
	require.NotNil(t, connector.Settings)
	require.NotNil(t, connector.Settings.Http)
	require.NotNil(t, connector.Settings.Http.ResponseTimeout)
	assert.Equal(t, 120*time.Second, *connector.Settings.Http.ResponseTimeout)
	assert.Equal(t, 120*time.Second, connector.ResponseTimeout())
}

// An explicit 0 means "no client-side budget; only the caller's context ends a stuck
// exchange" and must survive as 0 instead of being replaced by the default.
func TestConnectorSettingsHttpResponseTimeoutZeroMeansNoTimeout(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/connector-settings-http-response-timeout-zero.yaml")
	appConfig, err := config.NewAppConfig()
	require.NoError(t, err)

	connector := appConfig.UpstreamConfig.Upstreams[0].Connectors[0]
	require.NotNil(t, connector.Settings)
	require.NotNil(t, connector.Settings.Http)
	require.NotNil(t, connector.Settings.Http.ResponseTimeout)
	assert.Equal(t, time.Duration(0), *connector.Settings.Http.ResponseTimeout)
	assert.Equal(t, time.Duration(0), connector.ResponseTimeout())
}

func TestConnectorSettingsInvalidHttpResponseTimeoutThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/connector-settings-invalid-http-response-timeout.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during upstream 'eth-upstream' validation, cause: http response timeout can't be less than 0")
}

func TestConnectorSettingsGrpcResponseTimeoutParsed(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/connector-settings-grpc-response-timeout.yaml")
	appConfig, err := config.NewAppConfig()
	require.NoError(t, err)

	connector := appConfig.UpstreamConfig.Upstreams[0].Connectors[0]
	require.NotNil(t, connector.Settings.Grpc.ResponseTimeout)
	assert.Equal(t, 120*time.Second, *connector.Settings.Grpc.ResponseTimeout)
	assert.Equal(t, 120*time.Second, connector.ResponseTimeout())
}

func TestConnectorSettingsInvalidGrpcResponseTimeoutThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/connector-settings-invalid-grpc-response-timeout.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during upstream 'sui-upstream' validation, cause: grpc response timeout can't be less than 0")
}

// The mode decides the response-timeout a connector gets when the file sets none: the
// provider mode gives none at all. A websocket connector has no such setting in any mode.
func TestDefaultResponseTimeoutFollowsTheMode(t *testing.T) {
	tests := []struct {
		path string
		want time.Duration
	}{
		{"configs/upstreams/strict-head-connector.yaml", 60 * time.Second},
		{"configs/upstreams/provider-head-connector.yaml", 0},
	}
	for _, test := range tests {
		t.Run(test.path, func(t *testing.T) {
			t.Setenv(config.ConfigPathVar, test.path)
			appConfig, err := config.NewAppConfig()
			require.NoError(t, err)

			connectors := appConfig.UpstreamConfig.Upstreams[0].Connectors
			jsonRpc, websocket := connectors[0], connectors[1]
			require.NotNil(t, jsonRpc.Settings)
			require.NotNil(t, jsonRpc.Settings.Http)
			require.NotNil(t, jsonRpc.Settings.Http.ResponseTimeout)
			assert.Equal(t, test.want, *jsonRpc.Settings.Http.ResponseTimeout)
			assert.Equal(t, test.want, jsonRpc.ResponseTimeout())
			assert.Nil(t, websocket.Settings)
		})
	}
}

// http settings on a connector that has no http.Client would be silently ignored, so the
// config is rejected instead.
func TestConnectorSettingsHttpOnGrpcConnectorThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/connector-settings-http-on-grpc.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during upstream 'sui-upstream' validation, cause: http settings are not applicable to the 'grpc' connector")
}

func TestConnectorSettingsHttpOnWebsocketConnectorThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/connector-settings-http-on-websocket.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during upstream 'eth-upstream' validation, cause: http settings are not applicable to the 'websocket' connector")
}

func TestConnectorSettingsGrpcMaxResponseSizeDefaultsTo512MB(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/head-mode-poll.yaml")
	appConfig, err := config.NewAppConfig()
	require.NoError(t, err)

	connector := appConfig.UpstreamConfig.Upstreams[0].Connectors[0]
	assert.Equal(t, defaultGrpcSettings(), connector.Settings)
	assert.Equal(t, config.DefaultGrpcMaxResponseBytes, connector.GrpcMaxResponseBytes())
	assert.Equal(t, 512<<20, config.DefaultGrpcMaxResponseBytes)
}

func TestConnectorSettingsGrpcMaxResponseSizeParsed(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/connector-settings-grpc-max-response-size.yaml")
	appConfig, err := config.NewAppConfig()
	require.NoError(t, err)

	connector := appConfig.UpstreamConfig.Upstreams[0].Connectors[0]
	require.NotNil(t, connector.Settings)
	require.NotNil(t, connector.Settings.Grpc)
	assert.Equal(t, "64MB", connector.Settings.Grpc.MaxResponseSize)
	assert.Equal(t, 64<<20, connector.GrpcMaxResponseBytes())
}

func TestConnectorSettingsInvalidGrpcMaxResponseSizeThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/connector-settings-invalid-grpc-max-response-size.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during upstream 'sui-upstream' validation, cause: grpc max-response-size: size must be in KB or MB")
}

// grpc settings on a connector that is not a grpc client would be silently ignored, so the
// config is rejected instead.
func TestConnectorSettingsGrpcOnHttpConnectorThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/connector-settings-grpc-on-http.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during upstream 'eth-upstream' validation, cause: grpc settings are not applicable to the 'json-rpc' connector")
}

func TestConnectorNotDeclaredBySpecThenError(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/connector-not-in-spec.yaml")
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "error during upstream 'eth-upstream' validation, cause: connector 'grpc' is not supported by the 'eth' method spec of chain 'ethereum'")
}

// headThrottleOff is what an upstream gets in default mode when its chain sets no head-throttle.
func headThrottleOff() *config.HeadThrottleConfig {
	return &config.HeadThrottleConfig{
		Enabled:           new(false),
		SpeedFactor:       10,
		MinHeadsPerSecond: 10,
		Budget:            new(int64(2000)),
		CheckPeriod:       10 * time.Second,
	}
}
