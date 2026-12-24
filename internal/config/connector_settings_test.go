package config

import (
	"testing"
	"time"

	specs "github.com/drpcorg/public/pkg/methods"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every connector type must be classified as http-backed or not, so that adding a type
// forces a decision here instead of silently accepting http settings that nothing reads.
func TestIsHttpConnectorTypeCoversEveryConnectorType(t *testing.T) {
	httpBacked := map[string]bool{
		"json-rpc":        true,
		"tendermint":      true,
		"rest":            true,
		"rest-indexer":    true,
		"rest-additional": true,
		"websocket":       false,
		"grpc":            false,
	}

	for name, wantHttp := range httpBacked {
		connectorType := specs.GetApiConnectorType(name)
		require.NotEqual(t, specs.UnknownType, connectorType, "unknown connector type %q", name)
		assert.Equal(t, wantHttp, isHttpConnectorType(connectorType), "connector type %q", name)
	}
}

func TestConnectorSettingsValidate(t *testing.T) {
	negative := -5 * time.Second
	zero := time.Duration(0)
	finite := 30 * time.Second

	tests := []struct {
		name          string
		connectorName string
		settings      *ConnectorSettings
		wantErr       string
	}{
		{
			name:          "nil settings are always fine",
			connectorName: "grpc",
			settings:      nil,
		},
		{
			name:          "empty settings are fine on a non-http connector",
			connectorName: "grpc",
			settings:      &ConnectorSettings{},
		},
		{
			name:          "http settings on an http connector",
			connectorName: "rest",
			settings:      &ConnectorSettings{Http: &HttpConnectorSettings{ResponseTimeout: &finite}},
		},
		{
			name:          "explicit zero is allowed",
			connectorName: "rest",
			settings:      &ConnectorSettings{Http: &HttpConnectorSettings{ResponseTimeout: &zero}},
		},
		{
			name:          "unset response timeout is allowed",
			connectorName: "rest",
			settings:      &ConnectorSettings{Http: &HttpConnectorSettings{}},
		},
		{
			name:          "negative response timeout is rejected",
			connectorName: "rest",
			settings:      &ConnectorSettings{Http: &HttpConnectorSettings{ResponseTimeout: &negative}},
			wantErr:       "http response timeout can't be less than 0",
		},
		{
			name:          "http settings on grpc are rejected",
			connectorName: "grpc",
			settings:      &ConnectorSettings{Http: &HttpConnectorSettings{ResponseTimeout: &finite}},
			wantErr:       "http settings are not applicable to the 'grpc' connector",
		},
		{
			name:          "http settings on websocket are rejected",
			connectorName: "websocket",
			settings:      &ConnectorSettings{Http: &HttpConnectorSettings{ResponseTimeout: &finite}},
			wantErr:       "http settings are not applicable to the 'websocket' connector",
		},
		{
			name:          "grpc settings on a grpc connector",
			connectorName: "grpc",
			settings:      &ConnectorSettings{Grpc: &GrpcConnectorSettings{MaxResponseSize: "64MB"}},
		},
		{
			name:          "grpc settings on a grpc-additional connector",
			connectorName: "grpc-additional",
			settings:      &ConnectorSettings{Grpc: &GrpcConnectorSettings{MaxResponseSize: "64MB"}},
		},
		{
			name:          "unset max response size is allowed",
			connectorName: "grpc",
			settings:      &ConnectorSettings{Grpc: &GrpcConnectorSettings{}},
		},
		{
			name:          "the largest max response size grpc-go takes",
			connectorName: "grpc",
			settings:      &ConnectorSettings{Grpc: &GrpcConnectorSettings{MaxResponseSize: "2047MB"}},
		},
		{
			name:          "a max response size grpc-go can't take is rejected",
			connectorName: "grpc",
			settings:      &ConnectorSettings{Grpc: &GrpcConnectorSettings{MaxResponseSize: "2048MB"}},
			wantErr:       "grpc max-response-size can't exceed 2047MB",
		},
		{
			name:          "malformed max response size is rejected",
			connectorName: "grpc",
			settings:      &ConnectorSettings{Grpc: &GrpcConnectorSettings{MaxResponseSize: "512"}},
			wantErr:       "grpc max-response-size: size must be in KB or MB",
		},
		{
			name:          "grpc settings on rest are rejected",
			connectorName: "rest",
			settings:      &ConnectorSettings{Grpc: &GrpcConnectorSettings{MaxResponseSize: "64MB"}},
			wantErr:       "grpc settings are not applicable to the 'rest' connector",
		},
		{
			name:          "grpc response timeout on a grpc connector",
			connectorName: "grpc",
			settings:      &ConnectorSettings{Grpc: &GrpcConnectorSettings{ResponseTimeout: &finite}},
		},
		{
			name:          "grpc response timeout on a grpc-additional connector",
			connectorName: "grpc-additional",
			settings:      &ConnectorSettings{Grpc: &GrpcConnectorSettings{ResponseTimeout: &finite}},
		},
		{
			name:          "explicit zero grpc response timeout is allowed",
			connectorName: "grpc",
			settings:      &ConnectorSettings{Grpc: &GrpcConnectorSettings{ResponseTimeout: &zero}},
		},
		{
			name:          "negative grpc response timeout without a size",
			connectorName: "grpc",
			settings:      &ConnectorSettings{Grpc: &GrpcConnectorSettings{ResponseTimeout: &negative}},
			wantErr:       "grpc response timeout can't be less than 0",
		},
		{
			name:          "negative grpc response timeout beside a valid size",
			connectorName: "grpc",
			settings:      &ConnectorSettings{Grpc: &GrpcConnectorSettings{MaxResponseSize: "64MB", ResponseTimeout: &negative}},
			wantErr:       "grpc response timeout can't be less than 0",
		},
		{
			name:          "grpc response timeout on an http connector",
			connectorName: "rest",
			settings:      &ConnectorSettings{Grpc: &GrpcConnectorSettings{ResponseTimeout: &finite}},
			wantErr:       "grpc settings are not applicable to the 'rest' connector",
		},
		{
			name:          "grpc settings on websocket are rejected",
			connectorName: "websocket",
			settings:      &ConnectorSettings{Grpc: &GrpcConnectorSettings{MaxResponseSize: "64MB"}},
			wantErr:       "grpc settings are not applicable to the 'websocket' connector",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := test.settings.validate(test.connectorName, specs.GetApiConnectorType(test.connectorName))
			if test.wantErr == "" {
				assert.NoError(t, err)
			} else {
				assert.ErrorContains(t, err, test.wantErr)
			}
		})
	}
}

// The accessor is what both connectors actually read. It yields the value of whichever
// settings group carries one, and the default for every shape of missing settings - a config
// built by hand that never went through setDefaults - rather than panicking on a nil hop.
func TestApiConnectorConfigResponseTimeout(t *testing.T) {
	zero := time.Duration(0)
	finite := 120 * time.Second
	httpSettings := func(d *time.Duration) *ConnectorSettings {
		return &ConnectorSettings{Http: &HttpConnectorSettings{ResponseTimeout: d}}
	}
	grpcSettings := func(d *time.Duration) *ConnectorSettings {
		return &ConnectorSettings{Grpc: &GrpcConnectorSettings{ResponseTimeout: d}}
	}

	tests := []struct {
		name string
		conf *ApiConnectorConfig
		want time.Duration
	}{
		{"nil config", nil, 60 * time.Second},
		{"no settings", &ApiConnectorConfig{}, 60 * time.Second},
		{"empty settings", &ApiConnectorConfig{Settings: &ConnectorSettings{}}, 60 * time.Second},
		{"empty http group", &ApiConnectorConfig{Settings: httpSettings(nil)}, 60 * time.Second},
		{"empty grpc group", &ApiConnectorConfig{Settings: grpcSettings(nil)}, 60 * time.Second},
		{"http explicit", &ApiConnectorConfig{Settings: httpSettings(&finite)}, finite},
		{"http explicit zero", &ApiConnectorConfig{Settings: httpSettings(&zero)}, 0},
		{"grpc explicit", &ApiConnectorConfig{Settings: grpcSettings(&finite)}, finite},
		{"grpc explicit zero", &ApiConnectorConfig{Settings: grpcSettings(&zero)}, 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, test.conf.ResponseTimeout())
		})
	}
	assert.Equal(t, 60*time.Second, DefaultResponseTimeout)
}

// Defaulting is the one place that turns the mode into a value: a connector without a
// response-timeout gets one in the settings group of its own transport, 60s or - in the
// provider mode - none. An explicit value is never replaced.
func TestApiConnectorConfigSetDefaultsFillsResponseTimeout(t *testing.T) {
	httpTypes := []string{"json-rpc", "tendermint", "rest", "rest-indexer", "rest-additional"}
	grpcTypes := []string{"grpc", "grpc-additional"}
	modes := []struct {
		mode UpstreamMode
		want time.Duration
	}{
		{DefaultMode, 60 * time.Second},
		{StrictMode, 60 * time.Second},
		{ProviderMode, 0},
	}

	for _, m := range modes {
		for _, connectorType := range httpTypes {
			t.Run(string(m.mode)+"/"+connectorType, func(t *testing.T) {
				connector := &ApiConnectorConfig{Type: connectorType}
				connector.setDefaults(m.mode)

				require.NotNil(t, connector.Settings)
				require.NotNil(t, connector.Settings.Http)
				require.NotNil(t, connector.Settings.Http.ResponseTimeout)
				assert.Equal(t, m.want, *connector.Settings.Http.ResponseTimeout)
				assert.Nil(t, connector.Settings.Grpc)
				assert.Equal(t, m.want, connector.ResponseTimeout())
			})
		}
		for _, connectorType := range grpcTypes {
			t.Run(string(m.mode)+"/"+connectorType, func(t *testing.T) {
				connector := &ApiConnectorConfig{Type: connectorType}
				connector.setDefaults(m.mode)

				require.NotNil(t, connector.Settings)
				require.NotNil(t, connector.Settings.Grpc)
				require.NotNil(t, connector.Settings.Grpc.ResponseTimeout)
				assert.Equal(t, m.want, *connector.Settings.Grpc.ResponseTimeout)
				assert.Nil(t, connector.Settings.Http)
				assert.Equal(t, m.want, connector.ResponseTimeout())
			})
		}
		for _, connectorType := range []string{"websocket", "no-such-type"} {
			t.Run(string(m.mode)+"/"+connectorType, func(t *testing.T) {
				connector := &ApiConnectorConfig{Type: connectorType}
				connector.setDefaults(m.mode)

				assert.Nil(t, connector.Settings)
			})
		}
	}
}

func TestApiConnectorConfigSetDefaultsKeepsWhatTheFileSet(t *testing.T) {
	zero := time.Duration(0)
	finite := 120 * time.Second

	t.Run("an explicit http value in the provider mode", func(t *testing.T) {
		connector := &ApiConnectorConfig{Type: "rest", Settings: &ConnectorSettings{Http: &HttpConnectorSettings{ResponseTimeout: &finite}}}
		connector.setDefaults(ProviderMode)
		assert.Equal(t, finite, connector.ResponseTimeout())
	})

	t.Run("an explicit http zero in the default mode", func(t *testing.T) {
		connector := &ApiConnectorConfig{Type: "rest", Settings: &ConnectorSettings{Http: &HttpConnectorSettings{ResponseTimeout: &zero}}}
		connector.setDefaults(DefaultMode)
		assert.Equal(t, time.Duration(0), connector.ResponseTimeout())
	})

	t.Run("an explicit grpc value in the provider mode", func(t *testing.T) {
		connector := &ApiConnectorConfig{Type: "grpc", Settings: &ConnectorSettings{Grpc: &GrpcConnectorSettings{ResponseTimeout: &finite}}}
		connector.setDefaults(ProviderMode)
		assert.Equal(t, finite, connector.ResponseTimeout())
	})

	t.Run("an explicit grpc zero in the default mode", func(t *testing.T) {
		connector := &ApiConnectorConfig{Type: "grpc", Settings: &ConnectorSettings{Grpc: &GrpcConnectorSettings{ResponseTimeout: &zero}}}
		connector.setDefaults(DefaultMode)
		assert.Equal(t, time.Duration(0), connector.ResponseTimeout())
	})

	t.Run("the other grpc setting is kept beside the default", func(t *testing.T) {
		connector := &ApiConnectorConfig{Type: "grpc", Settings: &ConnectorSettings{Grpc: &GrpcConnectorSettings{MaxResponseSize: "64MB"}}}
		connector.setDefaults(ProviderMode)
		assert.Equal(t, "64MB", connector.Settings.Grpc.MaxResponseSize)
		require.NotNil(t, connector.Settings.Grpc.ResponseTimeout)
		assert.Equal(t, time.Duration(0), *connector.Settings.Grpc.ResponseTimeout)
	})

	// a group of the wrong transport is a config mistake; defaulting must leave it for
	// validation to reject
	t.Run("a group of the wrong transport is still rejected", func(t *testing.T) {
		wrong := 30 * time.Second
		connector := &ApiConnectorConfig{Type: "grpc", Settings: &ConnectorSettings{Http: &HttpConnectorSettings{ResponseTimeout: &wrong}}}
		connector.setDefaults(ProviderMode)

		assert.Equal(t, wrong, *connector.Settings.Http.ResponseTimeout)
		err := connector.Settings.validate("grpc", connector.GetApiConnectorType())
		assert.ErrorContains(t, err, "http settings are not applicable to the 'grpc' connector")
	})
}

// The accessor is what the grpc connector actually reads, so it must yield the default for
// every shape of missing settings rather than panicking on a nil hop.
func TestApiConnectorConfigGrpcMaxResponseBytes(t *testing.T) {
	var nilConfig *ApiConnectorConfig
	assert.Equal(t, DefaultGrpcMaxResponseBytes, nilConfig.GrpcMaxResponseBytes())
	assert.Equal(t, DefaultGrpcMaxResponseBytes, (&ApiConnectorConfig{}).GrpcMaxResponseBytes())
	assert.Equal(t, DefaultGrpcMaxResponseBytes,
		(&ApiConnectorConfig{Settings: &ConnectorSettings{}}).GrpcMaxResponseBytes())
	assert.Equal(t, DefaultGrpcMaxResponseBytes,
		(&ApiConnectorConfig{Settings: &ConnectorSettings{Grpc: &GrpcConnectorSettings{}}}).GrpcMaxResponseBytes())

	configured := &ApiConnectorConfig{Settings: &ConnectorSettings{Grpc: &GrpcConnectorSettings{MaxResponseSize: "64MB"}}}
	assert.Equal(t, 64<<20, configured.GrpcMaxResponseBytes())

	kilobytes := &ApiConnectorConfig{Settings: &ConnectorSettings{Grpc: &GrpcConnectorSettings{MaxResponseSize: "512KB"}}}
	assert.Equal(t, 512<<10, kilobytes.GrpcMaxResponseBytes())
	assert.Equal(t, 512<<20, DefaultGrpcMaxResponseBytes)
}
