package connectors_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/drpcorg/nodecore/internal/config"
	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams/connectors"
	specs "github.com/drpcorg/public/pkg/methods"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// slowBodyServer answers immediately with headers and the first bytes of a body, then stalls
// before finishing it - the shape of a large REST response that takes longer than a client-side
// budget to stream.
func slowBodyServer(t *testing.T, stall time.Duration) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"data":["`))
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		time.Sleep(stall)
		_, _ = w.Write([]byte(`slow"]}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// slowConnectorConfig builds the connector config the way a parsed YAML upstream would: a nil
// responseTimeout means the connector carries no http settings at all.
func slowConnectorConfig(url string, responseTimeout *time.Duration) *config.ApiConnectorConfig {
	connector := &config.ApiConnectorConfig{Url: url}
	if responseTimeout != nil {
		connector.Settings = &config.ConnectorSettings{
			Http: &config.HttpConnectorSettings{ResponseTimeout: responseTimeout},
		}
	}
	return connector
}

func readStreamedBody(t *testing.T, ctx context.Context, connectorConfig *config.ApiConnectorConfig) ([]byte, error) {
	t.Helper()
	connector, err := connectors.NewHttpConnector(connectorConfig, specs.RestConnector, "", "test-upstream")
	require.NoError(t, err)

	req := protocol.NewStreamUpstreamRestRequest("1", "GET#/slow", nil, nil, "")
	r := connector.SendRequest(ctx, req)
	require.False(t, r.HasError(), "headers arrive immediately, so the request itself must not fail")
	require.True(t, r.HasStream())

	return io.ReadAll(r.EncodeResponse([]byte("1")))
}

// The connector's settings.http.response-timeout is the total budget for the exchange, body
// included: a body that streams for longer than the budget is cut, while 0 disables the
// client-side budget entirely and leaves termination to the caller's context.
func TestHttpConnectorHttpResponseTimeout(t *testing.T) {
	srv := slowBodyServer(t, 300*time.Millisecond)

	short := 100 * time.Millisecond
	none := time.Duration(0)

	t.Run("a body slower than the timeout is cut with a timeout error", func(t *testing.T) {
		_, err := readStreamedBody(t, context.Background(), slowConnectorConfig(srv.URL, &short))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "Client.Timeout")
	})

	t.Run("zero timeout streams the whole body however slow", func(t *testing.T) {
		body, err := readStreamedBody(t, context.Background(), slowConnectorConfig(srv.URL, &none))
		require.NoError(t, err)
		assert.Equal(t, `{"data":["slow"]}`, string(body))
	})

	t.Run("zero timeout still ends when the caller's context does", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		_, err := readStreamedBody(t, ctx, slowConnectorConfig(srv.URL, &none))
		require.Error(t, err, "with no client-side budget the caller's context is the only terminator")
	})

	t.Run("no http settings falls back to the default budget", func(t *testing.T) {
		body, err := readStreamedBody(t, context.Background(), slowConnectorConfig(srv.URL, nil))
		require.NoError(t, err, "the default budget is far longer than this body takes")
		assert.Equal(t, `{"data":["slow"]}`, string(body))
	})
}

// slowHeadersServer sends nothing at all for the given time and then answers in full - the
// shape of a request the node computes for a long time before its first byte.
func slowHeadersServer(t *testing.T, wait time.Duration) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(wait):
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":["late"]}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// response-timeout is the budget of the whole exchange, the wait for response headers
// included: it ends a node that is slow to start answering, and 0 lifts that budget. The
// transport's own 60s limit on the wait for headers is a separate thing and is not touched by
// the setting.
func TestHttpConnectorResponseTimeoutBoundsTheWaitForHeaders(t *testing.T) {
	srv := slowHeadersServer(t, 300*time.Millisecond)
	send := func(responseTimeout time.Duration) protocol.ResponseHolder {
		connector, err := connectors.NewHttpConnector(slowConnectorConfig(srv.URL, &responseTimeout), specs.RestConnector, "", "test-upstream")
		require.NoError(t, err)
		return connector.SendRequest(context.Background(), protocol.NewStreamUpstreamRestRequest("1", "GET#/slow", nil, nil, ""))
	}

	t.Run("headers slower than the timeout fail the request", func(t *testing.T) {
		response := send(100 * time.Millisecond)
		assert.True(t, response.HasError())
	})

	t.Run("zero timeout does not cut a slow start", func(t *testing.T) {
		response := send(0)
		require.False(t, response.HasError(), "unexpected error: %v", response.GetError())
		body, err := io.ReadAll(response.EncodeResponse([]byte("1")))
		require.NoError(t, err)
		assert.Equal(t, `{"data":["late"]}`, string(body))
	})
}

// A streamed response whose body nobody reads - the answer of a hedged request that lost -
// must not hold its upstream request open: ending the context it was sent on releases it,
// with no response timeout and without anyone closing the body.
func TestHttpConnectorReleasesAnUnreadStreamWhenItsContextEnds(t *testing.T) {
	released := make(chan struct{})
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"data":["`))
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		select {
		case <-r.Context().Done():
			close(released)
		case <-stop:
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(stop) })

	none := time.Duration(0)
	connector, err := connectors.NewHttpConnector(slowConnectorConfig(srv.URL, &none), specs.RestConnector, "", "test-upstream")
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	response := connector.SendRequest(ctx, protocol.NewStreamUpstreamRestRequest("1", "GET#/slow", nil, nil, ""))
	require.False(t, response.HasError(), "unexpected error: %v", response.GetError())
	require.True(t, response.HasStream())

	cancel()

	select {
	case <-released:
	case <-time.After(2 * time.Second):
		t.Fatal("the upstream request stayed open after its context ended")
	}
}
