package config_test

import (
	"testing"
	"time"

	"github.com/drpcorg/nodecore/internal/config"
	"github.com/drpcorg/nodecore/internal/upstreams/compatible_clients"
	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/public/pkg/methods"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNoConfigFileThenError(t *testing.T) {
	_, err := config.NewAppConfig()
	assert.ErrorContains(t, err, "open ./nodecore.yml: no such file or directory")
}

func TestReadFullConfig(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/upstreams/valid-full-config.yaml")
	appConfig, err := config.NewAppConfig()
	require.NoError(t, err)

	expected := &config.AppConfig{
		AppStorages: []config.AppStorageConfig{
			{
				Name: "redis-storage-1",
				Redis: &config.RedisStorageConfig{
					FullUrl:  "redis://localhost:6379/0",
					Address:  "localhost:6379",
					Username: "username",
					Password: "password",
					DB:       new(2),
					Timeouts: &config.RedisStorageTimeoutsConfig{
						ConnectTimeout: new(1 * time.Second),
						ReadTimeout:    new(2 * time.Second),
						WriteTimeout:   new(3 * time.Second),
					},
					Pool: &config.RedisStoragePoolConfig{
						Size:            35,
						PoolTimeout:     new(5 * time.Second),
						MinIdleConns:    10,
						MaxIdleConns:    50,
						MaxActiveConns:  45,
						ConnMaxIdleTime: new(60 * time.Second),
						ConnMaxLifeTime: new(60 * time.Minute),
					},
				},
			},
			{
				Name: "postgres-storage-1",
				Postgres: &config.PostgresStorageConfig{
					Url: "postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable",
				},
			},
		},
		IntegrationConfig: &config.IntegrationConfig{
			Drpc: &config.DrpcIntegrationConfig{
				Url:            "http://localhost:9090",
				RequestTimeout: 35 * time.Second,
			},
		},
		StatsConfig: &config.StatsConfig{
			Enabled:       true,
			Type:          config.Drpc,
			FlushInterval: 5 * time.Minute,
		},
		ConfigReload: &config.ConfigReloadConfig{},
		ServerConfig: &config.ServerConfig{
			Port:       9095,
			HealthPort: 9096,
			PyroscopeConfig: &config.PyroscopeConfig{
				Enabled:  true,
				Url:      "url",
				Username: "pyro-username",
				Password: "pyro-password",
			},
			TlsConfig: &config.TlsConfig{
				Enabled:     true,
				Certificate: "/path/cert",
				Key:         "/path/key",
				Ca:          "/path/ca",
			},
			GrpcAuthConfig: &config.GrpcAuthConfig{
				PublicKeyOwner: "drpc",
				SessionTTL:     24 * time.Hour,
			},
			Limits: &config.LimitsConfig{
				MaxRequestSize: "32MB",
				MaxBatchSize:   1000,
			},
		},
		AuthConfig: &config.AuthConfig{
			Enabled: true,
			RequestStrategyConfig: &config.RequestStrategyConfig{
				Type: config.Jwt,
				JwtRequestStrategyConfig: &config.JwtRequestStrategyConfig{
					PublicKey:          "/path/to/key",
					AllowedIssuer:      "my-super",
					ExpirationRequired: true,
				},
			},
			KeyConfigs: []*config.KeyConfig{
				{
					Id:   "other-key",
					Type: config.Local,
					LocalKeyConfig: &config.LocalKeyConfig{
						Key: "asadasdjabdhjabshjd",
						KeySettingsConfig: &config.KeySettingsConfig{
							AllowedIps: []string{"192.0.0.1", "127.0.0.1"},
							Methods: &config.AuthMethods{
								Allowed:   []string{"eth_test"},
								Forbidden: []string{"eth_syncing"},
							},
							AuthContracts: &config.AuthContracts{
								Allowed: []string{"0xfde26a190bfd8c43040c6b5ebf9bc7f8c934c80a"},
							},
						},
					},
				},
				{
					Id:   "drpc-super-key",
					Type: config.Drpc,
					DrpcKeyConfig: &config.DrpcKeyConfig{
						Owner: &config.DrpcOwnerConfig{
							Id:       "id",
							ApiToken: "apiToken",
						},
					},
				},
			},
		},
		CacheConfig: &config.CacheConfig{
			ReceiveTimeout: 1 * time.Second,
			CacheConnectors: []*config.CacheConnectorConfig{
				{
					Id:     "memory-connector",
					Driver: config.Memory,
					Memory: &config.MemoryCacheConnectorConfig{
						MaxItems:              1000,
						ExpiredRemoveInterval: 10 * time.Second,
					},
				},
				{
					Id:     "redis-connector",
					Driver: config.Redis,
					Redis: &config.RedisCacheConnectorConfig{
						StorageName: "redis-storage-1",
					},
				},
				{
					Id:     "postgresql-connector",
					Driver: config.Postgres,
					Postgres: &config.PostgresCacheConnectorConfig{
						StorageName:           "postgres-storage-1",
						QueryTimeout:          new(5 * time.Second),
						CacheTable:            "cache",
						ExpiredRemoveInterval: 10 * time.Second,
					},
				},
			},
			CachePolicies: []*config.CachePolicyConfig{
				{
					Id:               "super_policy",
					Chain:            "optimism|polygon | ethereum",
					Method:           "*getBlock*",
					FinalizationType: config.None,
					CacheEmpty:       true,
					Connector:        "memory-connector",
					ObjectMaxSize:    "10KB",
					TTL:              "10s",
				},
			},
		},
		UpstreamConfig: &config.UpstreamConfig{
			Mode:              config.DefaultMode,
			BalancingStrategy: config.RatingBalancingStrategy,
			IntegrityConfig:   &config.IntegrityConfig{},
			CompatibleClients: &config.CompatibleClientsConfig{
				Enabled:         new(false),
				AllowUndetected: new(true),
				Url:             compatible_clients.DefaultUrl,
				RefreshInterval: 10 * time.Minute,
			},
			ScorePolicyConfig: &config.ScorePolicyConfig{
				CalculationInterval:     10 * time.Second,
				CalculationFunctionName: config.DefaultLatencyPolicyFuncName,
			},
			FailsafeConfig: &config.FailsafeConfig{
				RetryConfig: &config.RetryConfig{
					Attempts: 10,
					Delay:    2 * time.Second,
					MaxDelay: new(5 * time.Second),
					Jitter:   new(3 * time.Second),
				},
				HedgeConfig: &config.HedgeConfig{
					Delay: 500 * time.Millisecond,
					Count: 2,
				},
			},
			ChainDefaults: map[string]*config.ChainDefaults{
				"ethereum": {
					PollInterval: 2 * time.Minute,
				},
			},
			Upstreams: []*config.Upstream{
				{
					Id:            "eth-upstream",
					HeadConnector: specs.WebsocketConnector.String(),
					HeadMode:      config.HeadModeSubscribe,
					HeadThrottle:  headThrottleOff(),
					PollInterval:  3 * time.Minute,
					ChainName:     "ethereum",
					RateLimit: &config.RateLimiterConfig{
						Rules: []config.RateLimitRule{
							{
								Method:   "eth_getBlockByNumber",
								Requests: 100,
								Period:   time.Second,
							},
							{
								Pattern:  "eth_getBlockByNumber|eth_getBlockByHash",
								Requests: 50,
								Period:   time.Second,
							},
							{
								Pattern:  "trace_.*",
								Requests: 5,
								Period:   2 * time.Minute,
							},
						},
					},
					Methods: &config.MethodsConfig{
						BanDuration: 5 * time.Minute,
					},
					Connectors: []*config.ApiConnectorConfig{
						{
							Type: specs.JsonRpcConnector.String(),
							Url:  "https://test.com",
							Headers: map[string]string{
								"Key": "Value",
							},
							ResponseHeaderDeny: []string{
								"trace-header",
								"test",
							},
							Settings: defaultHttpSettings(),
						},
						{
							Type: specs.WebsocketConnector.String(),
							Url:  "wss://test.com",
						},
					},
					FailsafeConfig: &config.FailsafeConfig{
						RetryConfig: &config.RetryConfig{
							MaxDelay: new(1 * time.Second),
							Attempts: 5,
							Delay:    500 * time.Millisecond,
							Jitter:   new(6 * time.Second),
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
				{
					Id:            "another",
					HeadConnector: specs.RestConnector.String(),
					HeadMode:      config.HeadModeSubscribe,
					HeadThrottle:  headThrottleOff(),
					PollInterval:  1 * time.Minute,
					ChainName:     "cosmos-hub",
					Labels:        config.UpstreamLabels{"has_grpc": "true"},
					Methods: &config.MethodsConfig{
						BanDuration: 5 * time.Minute,
					},

					RateLimit: &config.RateLimiterConfig{Rules: nil},
					FailsafeConfig: &config.FailsafeConfig{
						RetryConfig: &config.RetryConfig{
							Attempts: 7,
						},
					},
					Connectors: []*config.ApiConnectorConfig{
						{
							Type:     specs.RestConnector.String(),
							Url:      "https://test.com",
							Settings: defaultHttpSettings(),
						},
						{
							Type: specs.GrpcConnector.String(),
							Url:  "https://test-grpc.com",
							Headers: map[string]string{
								"key": "value",
							},
							Settings: defaultGrpcSettings(),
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

	// exported values only: the parsed-from bytes the config keeps for reloads are not part
	// of what this test pins down
	assert.EqualExportedValues(t, expected, appConfig)
}
