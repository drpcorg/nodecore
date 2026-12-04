package config

import (
	"crypto/tls"
	"fmt"
)

// ServerTLSConfig loads the certificate and builds the tls.Config shared by the HTTP and gRPC listeners.
func (t *TlsConfig) ServerTLSConfig() (*tls.Config, error) {
	cert, err := tls.LoadX509KeyPair(t.Certificate, t.Key)
	if err != nil {
		return nil, fmt.Errorf("failed to load the tls certificate: %w", err)
	}
	cfg := &tls.Config{Certificates: []tls.Certificate{cert}}
	if t.PostQuantumOnly {
		cfg.MinVersion = tls.VersionTLS13
		cfg.CurvePreferences = []tls.CurveID{tls.X25519MLKEM768}
	}
	return cfg, nil
}
