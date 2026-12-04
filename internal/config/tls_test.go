package config_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/drpcorg/nodecore/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTlsPostQuantumOnlyParsed(t *testing.T) {
	t.Setenv(config.ConfigPathVar, "configs/server/server-config-tls-post-quantum-only.yaml")
	appConfig, err := config.NewAppConfig()
	require.NoError(t, err)
	assert.True(t, appConfig.ServerConfig.TlsConfig.PostQuantumOnly)
}

func TestServerTLSConfigMissingCertificateThenError(t *testing.T) {
	tlsConfig := &config.TlsConfig{Enabled: true, Certificate: "/nonexistent/cert", Key: "/nonexistent/key"}
	_, err := tlsConfig.ServerTLSConfig()
	assert.ErrorContains(t, err, "failed to load the tls certificate")
}

func TestServerTLSConfigByDefaultAcceptsClassicalKeyExchange(t *testing.T) {
	certPath, keyPath := writeTestCert(t)
	serverTLS, err := (&config.TlsConfig{Enabled: true, Certificate: certPath, Key: keyPath}).ServerTLSConfig()
	require.NoError(t, err)

	state, err := handshake(t, serverTLS, &tls.Config{InsecureSkipVerify: true, CurvePreferences: []tls.CurveID{tls.X25519}})
	require.NoError(t, err)
	assert.Equal(t, tls.X25519, state.CurveID)

	state, err = handshake(t, serverTLS, &tls.Config{InsecureSkipVerify: true, MaxVersion: tls.VersionTLS12})
	require.NoError(t, err)
	assert.Equal(t, uint16(tls.VersionTLS12), state.Version)
}

func TestServerTLSConfigPostQuantumOnly(t *testing.T) {
	certPath, keyPath := writeTestCert(t)
	serverTLS, err := (&config.TlsConfig{Enabled: true, Certificate: certPath, Key: keyPath, PostQuantumOnly: true}).ServerTLSConfig()
	require.NoError(t, err)

	t.Run("hybrid client", func(te *testing.T) {
		state, err := handshake(te, serverTLS, &tls.Config{InsecureSkipVerify: true})
		require.NoError(te, err)
		assert.Equal(te, uint16(tls.VersionTLS13), state.Version)
		assert.Equal(te, tls.X25519MLKEM768, state.CurveID)
	})
	t.Run("classical-only client", func(te *testing.T) {
		_, err := handshake(te, serverTLS, &tls.Config{InsecureSkipVerify: true, CurvePreferences: []tls.CurveID{tls.X25519, tls.CurveP256}})
		assert.Error(te, err)
	})
	t.Run("TLS 1.2 client", func(te *testing.T) {
		_, err := handshake(te, serverTLS, &tls.Config{InsecureSkipVerify: true, MaxVersion: tls.VersionTLS12})
		assert.Error(te, err)
	})
}

func handshake(t *testing.T, serverTLS, clientTLS *tls.Config) (tls.ConnectionState, error) {
	t.Helper()
	listener, err := tls.Listen("tcp", "127.0.0.1:0", serverTLS)
	require.NoError(t, err)
	defer func() { _ = listener.Close() }()
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		_ = conn.(*tls.Conn).Handshake()
		_ = conn.Close()
	}()

	conn, err := tls.Dial("tcp", listener.Addr().String(), clientTLS)
	if err != nil {
		return tls.ConnectionState{}, err
	}
	defer func() { _ = conn.Close() }()
	return conn.ConnectionState(), nil
}

func writeTestCert(t *testing.T) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	keyDer, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)

	dir := t.TempDir()
	certPath := filepath.Join(dir, "server.crt")
	keyPath := filepath.Join(dir, "server.key")
	require.NoError(t, os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600))
	require.NoError(t, os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDer}), 0o600))
	return certPath, keyPath
}
