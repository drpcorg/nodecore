package config

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"time"

	mapset "github.com/deckarep/golang-set/v2"
	"github.com/drpcorg/nodecore/pkg/utils"
)

type ServerConfig struct {
	Port            int              `yaml:"port,omitempty"`
	GrpcPort        int              `yaml:"grpc-port,omitempty"`
	MetricsPort     int              `yaml:"metrics-port,omitempty"`
	PprofPort       int              `yaml:"pprof-port,omitempty"`
	HealthPort      int              `yaml:"health-port,omitempty"`
	TlsConfig       *TlsConfig       `yaml:"tls,omitempty"`
	PyroscopeConfig *PyroscopeConfig `yaml:"pyroscope-config,omitempty"`
	GrpcAuthConfig  *GrpcAuthConfig  `yaml:"grpc-auth,omitempty"`
	TorUrl          string           `yaml:"tor-url,omitempty"`
	// GrpcIngressPort runs the chain-ingress gRPC server: native gRPC clients
	// call chain methods ("/sui.rpc.v2.../GetObject") directly, with the chain
	// and api key in the x-nodecore-chain / x-nodecore-key metadata. It is a separate
	// server from the dshackle one on grpc-port (different clients, auth and
	// codec), reusing the same tls config. 0 (the default) disables it.
	GrpcIngressPort int `yaml:"grpc-ingress-port,omitempty"`
	// TrustedProxies lists CIDRs (or bare IPs) of reverse proxies in front of
	// nodecore. X-Forwarded-For is only honored when the direct peer matches one
	// of these; otherwise the direct peer is used as the client IP. Empty (the
	// default) keeps the legacy behavior of treating every X-Forwarded-For entry
	// as a client IP.
	TrustedProxies []string `yaml:"trusted-proxies,omitempty"`
	// RoutingHeaders lets a client restrict a request to a config group-label
	// (X-Nodecore-Group-Label) or to named upstreams (X-Nodecore-Upstream-Id).
	// Off by default: the headers override the routing the operator configured.
	RoutingHeaders bool `yaml:"routing-headers,omitempty"`
	// Limits bounds what a single client request may ask of nodecore. Nothing
	// is limited unless a field is set.
	Limits *LimitsConfig `yaml:"limits,omitempty"`

	// trustedProxyPrefixes is TrustedProxies parsed once during validation.
	trustedProxyPrefixes []netip.Prefix
}

// TrustedProxyPrefixes returns the trusted proxy list parsed at config load
// time. It is empty when no trusted proxies are configured.
func (s *ServerConfig) TrustedProxyPrefixes() []netip.Prefix {
	if s == nil {
		return nil
	}
	return s.trustedProxyPrefixes
}

// LimitsConfig holds the client request limits. Every field is optional and
// its zero value means "no limit".
type LimitsConfig struct {
	// MaxRequestSize caps one request as the handler reads it: an HTTP body
	// (after decoding, when it arrives compressed) or one WebSocket message.
	// A size string such as "512KB" or "32MB".
	MaxRequestSize string `yaml:"max-request-size,omitempty"`
	// MaxBatchSize caps the number of items in one JSON-RPC batch, over HTTP
	// and WebSocket alike.
	MaxBatchSize int `yaml:"max-batch-size,omitempty"`
}

// MaxRequestBytes is MaxRequestSize in bytes, or 0 when no limit is set.
func (l *LimitsConfig) MaxRequestBytes() int64 {
	if l.MaxRequestSize == "" {
		return 0
	}
	// the string is checked by validate at config load; a hand-built config
	// with a malformed size limits nothing rather than everything
	maxRequestBytes, err := parseSize(l.MaxRequestSize)
	if err != nil {
		return 0
	}
	return maxRequestBytes
}

const SecureSignedLabel = "secure-signed"

type GrpcAuthConfig struct {
	Enabled                bool          `yaml:"enabled"`
	PublicKeyOwner         string        `yaml:"public-key-owner,omitempty"`
	ProviderPrivateKeyPath string        `yaml:"provider-private-key-path,omitempty"`
	ExternalPublicKeyPath  string        `yaml:"external-public-key-path,omitempty"`
	SessionTTL             time.Duration `yaml:"session-ttl,omitempty"`
}

func (g *GrpcAuthConfig) Disabled() bool {
	return !g.Enabled || g.ProviderPrivateKeyPath == ""
}

type PyroscopeConfig struct {
	Enabled        bool              `yaml:"enabled"`
	Url            string            `yaml:"url"`
	Username       string            `yaml:"username"`
	Password       string            `yaml:"password"`
	AdditionalTags map[string]string `yaml:"additional-tags"`
}

func (p *PyroscopeConfig) GetServerAddress() string {
	return p.Url
}

func (p *PyroscopeConfig) GetServerUsername() string {
	return p.Username
}

func (p *PyroscopeConfig) GetServerPassword() string {
	return p.Password
}

func (p *PyroscopeConfig) GetAdditionalTags() map[string]string {
	return p.AdditionalTags
}

type TlsConfig struct {
	Enabled     bool   `yaml:"enabled"`
	Certificate string `yaml:"certificate,omitempty"`
	Key         string `yaml:"key,omitempty"`
	Ca          string `yaml:"ca,omitempty"`
	// PostQuantumOnly restricts every TLS listener to TLS 1.3 with the hybrid X25519MLKEM768 key exchange.
	PostQuantumOnly bool `yaml:"post-quantum-only,omitempty"`
}

func (s *ServerConfig) validate() error {
	if s.Port < 0 {
		return fmt.Errorf("incorrect server port - %d", s.Port)
	}
	if s.GrpcPort < 0 {
		return fmt.Errorf("incorrect grpc port - %d", s.GrpcPort)
	}
	if s.GrpcIngressPort < 0 {
		return fmt.Errorf("incorrect grpc ingress port - %d", s.GrpcIngressPort)
	}
	if s.MetricsPort < 0 {
		return fmt.Errorf("incorrect metrics port - %d", s.MetricsPort)
	}
	if s.PprofPort < 0 {
		return fmt.Errorf("incorrect pprof port - %d", s.PprofPort)
	}
	if s.HealthPort < 0 {
		return fmt.Errorf("incorrect health port - %d", s.HealthPort)
	}

	ports := mapset.NewThreadUnsafeSet[int](s.Port)
	if ports.Contains(s.GrpcPort) && s.GrpcPort != 0 {
		return fmt.Errorf("grpc port %d is already in use", s.GrpcPort)
	}
	ports.Add(s.GrpcPort)
	if ports.Contains(s.GrpcIngressPort) && s.GrpcIngressPort != 0 {
		return fmt.Errorf("grpc ingress port %d is already in use", s.GrpcIngressPort)
	}
	ports.Add(s.GrpcIngressPort)
	if ports.Contains(s.MetricsPort) && s.MetricsPort != 0 {
		return fmt.Errorf("metrics port %d is already in use", s.MetricsPort)
	}
	ports.Add(s.MetricsPort)
	if ports.Contains(s.PprofPort) && s.PprofPort != 0 {
		return fmt.Errorf("pprof port %d is already in use", s.PprofPort)
	}
	ports.Add(s.PprofPort)
	if ports.Contains(s.HealthPort) && s.HealthPort != 0 {
		return fmt.Errorf("health port %d is already in use", s.HealthPort)
	}

	trustedProxyPrefixes, err := utils.ParseTrustedProxies(s.TrustedProxies)
	if err != nil {
		return fmt.Errorf("trusted-proxies validation error - %s", err.Error())
	}
	s.trustedProxyPrefixes = trustedProxyPrefixes

	if err := s.TlsConfig.validate(); err != nil {
		return fmt.Errorf("tls config validation error - %s", err.Error())
	}

	if err := s.PyroscopeConfig.validate(); err != nil {
		return err
	}

	if err := s.GrpcAuthConfig.validate(); err != nil {
		return err
	}

	if err := s.Limits.validate(); err != nil {
		return fmt.Errorf("limits validation error - %s", err.Error())
	}

	return nil
}

func (l *LimitsConfig) validate() error {
	if l.MaxRequestSize != "" {
		if _, err := parseSize(l.MaxRequestSize); err != nil {
			return fmt.Errorf("max-request-size: %s", err.Error())
		}
	}
	if l.MaxBatchSize < 0 {
		return errors.New("max-batch-size must not be negative")
	}
	return nil
}

func (t *TlsConfig) validate() error {
	if t.Enabled {
		if t.Certificate == "" {
			return errors.New("the tls certificate can't be empty")
		}
		if t.Key == "" {
			return errors.New("the tls certificate key can't be empty")
		}
	}
	return nil
}

func (p *PyroscopeConfig) validate() error {
	if p.Enabled {
		if p.Url == "" {
			return errors.New("pyroscope is enabled, url must be specified")
		}
		if p.Username == "" {
			return errors.New("pyroscope is enabled, username must be specified")
		}
		if p.Password == "" {
			return errors.New("pyroscope is enabled, password must be specified")
		}
	}

	return nil
}

func (g *GrpcAuthConfig) validate() error {
	if !g.Enabled {
		return nil
	}
	if g.PublicKeyOwner == "" {
		return errors.New("grpc auth is enabled, public-key-owner must be specified")
	}
	if strings.TrimSpace(g.ProviderPrivateKeyPath) == "" {
		return errors.New("grpc auth is enabled, provider-private-key-path must be specified")
	}
	if strings.TrimSpace(g.ExternalPublicKeyPath) == "" {
		return errors.New("grpc auth is enabled, external-public-key-path must be specified")
	}
	if _, err := os.Stat(g.ProviderPrivateKeyPath); err != nil {
		return fmt.Errorf("grpc auth provider-private-key-path is invalid: %w", err)
	}
	if _, err := os.Stat(g.ExternalPublicKeyPath); err != nil {
		return fmt.Errorf("grpc auth external-public-key-path is invalid: %w", err)
	}
	return nil
}
