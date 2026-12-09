package connectors_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/drpcorg/nodecore/internal/config"
	"github.com/drpcorg/nodecore/internal/dimensions"
	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/resilience"
	"github.com/drpcorg/nodecore/internal/upstreams/connectors"
	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/nodecore/pkg/test_utils"
	"github.com/drpcorg/nodecore/pkg/test_utils/mocks"
	"github.com/drpcorg/public/pkg/methods"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

func TestObserverConnectorSuccessfulResponse(t *testing.T) {
	tracker := dimensions.NewGenericDimensionTracker()
	hooks := []protocol.ResponseReceivedHook{dimensions.NewDimensionHook(tracker)}
	executor := resilience.NewUpstreamPolicyExecutor(&config.FailsafeConfig{})
	connectorMock := mocks.NewConnectorMock()
	observerConnector := connectors.NewObserverConnector(chains.ARBITRUM, "id", connectorMock, hooks, executor)

	body := protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: "eth_call", Params: nil}
	request := protocol.NewUpstreamJsonRpcRequest("223", body, false, "")
	request.RequestObserver().WithRequestKind(protocol.InternalUnary)
	responseHolder := protocol.NewSimpleHttpUpstreamResponse("1", []byte("res"), protocol.JsonRpc)
	connectorMock.On("SendRequest", mock.Anything, request).Return(responseHolder)

	result := observerConnector.SendRequest(context.Background(), request)
	time.Sleep(10 * time.Millisecond)
	dims := tracker.GetUpstreamDimensions(chains.ARBITRUM, "id", "eth_call")

	connectorMock.AssertExpectations(t)

	assert.Equal(t, responseHolder, result)
	assert.Equal(t, uint64(1), dims.GetTotalRequests())
	assert.Equal(t, uint64(0), dims.GetTotalErrors())
	assert.Equal(t, float64(0), dims.GetErrorRate())
	assert.Equal(t, uint64(0), dims.GetSuccessfulRetries())
	assert.True(t, dims.GetValueAtQuantile(0.9) > 0)
}

func TestObserverConnectorRetryRequest(t *testing.T) {
	tracker := dimensions.NewGenericDimensionTracker()
	hooks := []protocol.ResponseReceivedHook{dimensions.NewDimensionHook(tracker)}
	executor := resilience.NewUpstreamPolicyExecutor(&config.FailsafeConfig{
		RetryConfig: &config.RetryConfig{Attempts: 3, Delay: 10 * time.Millisecond},
	})
	connectorMock := mocks.NewConnectorMock()
	observerConnector := connectors.NewObserverConnector(chains.ARBITRUM, "id", connectorMock, hooks, executor)

	body := protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: "eth_call", Params: nil}
	request := protocol.NewUpstreamJsonRpcRequest("223", body, false, "")
	request.RequestObserver().WithRequestKind(protocol.InternalUnary)
	responseHolder := protocol.NewSimpleHttpUpstreamResponse("1", []byte("res"), protocol.JsonRpc)
	connectorMock.
		On("SendRequest", mock.Anything, mock.MatchedBy(test_utils.UpstreamJsonRpcRequestMatcher(request))).
		Return(protocol.NewReplyError("1", protocol.ServerError(), protocol.JsonRpc, protocol.PartialFailure)).Once()
	connectorMock.
		On("SendRequest", mock.Anything, mock.MatchedBy(test_utils.UpstreamJsonRpcRequestMatcher(request))).
		Return(responseHolder).Once()

	result := observerConnector.SendRequest(context.Background(), request)
	time.Sleep(10 * time.Millisecond)
	dims := tracker.GetUpstreamDimensions(chains.ARBITRUM, "id", "eth_call")

	connectorMock.AssertExpectations(t)

	assert.Equal(t, responseHolder, result)
	assert.Equal(t, uint64(2), dims.GetTotalRequests())
	assert.Equal(t, uint64(1), dims.GetTotalErrors())
	assert.Equal(t, 0.5, dims.GetErrorRate())
	assert.Equal(t, uint64(1), dims.GetSuccessfulRetries())
	assert.True(t, dims.GetValueAtQuantile(0.9) > 0)
}

func TestObserverConnectorSkipUpstreamRetrySendsOnce(t *testing.T) {
	tracker := dimensions.NewGenericDimensionTracker()
	hooks := []protocol.ResponseReceivedHook{dimensions.NewDimensionHook(tracker)}
	executor := resilience.NewUpstreamPolicyExecutor(&config.FailsafeConfig{
		RetryConfig: &config.RetryConfig{Attempts: 3, Delay: 10 * time.Millisecond},
	})
	connectorMock := mocks.NewConnectorMock()
	observerConnector := connectors.NewObserverConnector(chains.ARBITRUM, "id", connectorMock, hooks, executor)

	body := protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: "eth_call", Params: nil}
	request := protocol.NewUpstreamJsonRpcRequest("223", body, false, "")
	request.RequestObserver().WithRequestKind(protocol.InternalUnary)
	request.RequestOptions().SetConfigOverrides(protocol.ConfigOverrides{SkipUpstreamRetry: true})
	failure := protocol.NewReplyError("1", protocol.ServerError(), protocol.JsonRpc, protocol.PartialFailure)
	connectorMock.
		On("SendRequest", mock.Anything, mock.MatchedBy(test_utils.UpstreamJsonRpcRequestMatcher(request))).
		Return(failure).Once()
	// what a retry would get; with the retry switched off nobody asks for it
	connectorMock.
		On("SendRequest", mock.Anything, mock.MatchedBy(test_utils.UpstreamJsonRpcRequestMatcher(request))).
		Return(protocol.NewSimpleHttpUpstreamResponse("1", []byte("res"), protocol.JsonRpc)).Maybe()

	result := observerConnector.SendRequest(context.Background(), request)
	time.Sleep(10 * time.Millisecond)
	dims := tracker.GetUpstreamDimensions(chains.ARBITRUM, "id", "eth_call")

	connectorMock.AssertNumberOfCalls(t, "SendRequest", 1)

	assert.Equal(t, failure, result)
	assert.Equal(t, uint64(1), dims.GetTotalRequests())
	assert.Equal(t, uint64(1), dims.GetTotalErrors())
	assert.Equal(t, uint64(0), dims.GetSuccessfulRetries())
}

func TestObserverConnectorTypeTheSameAsDelegate(t *testing.T) {
	tests := []struct {
		name          string
		connectorType specs.ApiConnectorType
	}{
		{
			name:          "json-rpc type",
			connectorType: specs.JsonRpcConnector,
		},
		{
			name:          "ws type",
			connectorType: specs.WebsocketConnector,
		},
		{
			name:          "rest type",
			connectorType: specs.RestConnector,
		},
		{
			name:          "grpc type",
			connectorType: specs.GrpcConnector,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(te *testing.T) {
			connectorMock := mocks.NewConnectorMockWithType(test.connectorType)
			observerConnector := connectors.NewObserverConnector(chains.ARBITRUM, "id", connectorMock, nil, nil)

			assert.Equal(te, test.connectorType, observerConnector.GetType())
		})
	}
}

func TestObserverConnectorRetryableNonRetryableErrors(t *testing.T) {
	tests := []struct {
		name          string
		expectedError uint64
		errorResponse protocol.ResponseHolder
	}{
		{
			name:          "retryable error",
			expectedError: 1,
			errorResponse: protocol.NewReplyError("1", protocol.ServerError(), protocol.JsonRpc, protocol.PartialFailure),
		},
		{
			name:          "non retryable error",
			expectedError: 0,
			errorResponse: protocol.NewReplyError("1", protocol.CtxError(errors.New("err")), protocol.JsonRpc, protocol.TotalFailure),
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(te *testing.T) {
			tracker := dimensions.NewGenericDimensionTracker()
			hooks := []protocol.ResponseReceivedHook{dimensions.NewDimensionHook(tracker)}
			executor := resilience.NewUpstreamPolicyExecutor(&config.FailsafeConfig{})
			connectorMock := mocks.NewConnectorMock()
			observerConnector := connectors.NewObserverConnector(chains.ARBITRUM, "id", connectorMock, hooks, executor)

			body := protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: "eth_call", Params: nil}
			request := protocol.NewUpstreamJsonRpcRequest("223", body, false, "")
			request.RequestObserver().WithRequestKind(protocol.InternalUnary)
			connectorMock.On("SendRequest", mock.Anything, request).Return(test.errorResponse)

			result := observerConnector.SendRequest(context.Background(), request)
			time.Sleep(10 * time.Millisecond)
			dims := tracker.GetUpstreamDimensions(chains.ARBITRUM, "id", "eth_call")

			connectorMock.AssertExpectations(te)

			assert.Equal(te, test.errorResponse, result)
			assert.Equal(te, uint64(1), dims.GetTotalRequests())
			assert.Equal(te, test.expectedError, dims.GetTotalErrors())
			assert.Equal(te, float64(test.expectedError), dims.GetErrorRate())
			assert.Equal(te, uint64(0), dims.GetSuccessfulRetries())
			assert.True(te, dims.GetValueAtQuantile(0.9) > 0)
		})
	}
}
