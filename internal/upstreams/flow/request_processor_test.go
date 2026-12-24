package flow_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	mapset "github.com/deckarep/golang-set/v2"
	"github.com/drpcorg/nodecore/internal/config"
	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/resilience"
	"github.com/drpcorg/nodecore/internal/upstreams"
	"github.com/drpcorg/nodecore/internal/upstreams/connectors"
	"github.com/drpcorg/nodecore/internal/upstreams/flow"
	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/nodecore/pkg/test_utils"
	"github.com/drpcorg/nodecore/pkg/test_utils/mocks"
	"github.com/drpcorg/nodecore/pkg/test_utils/specs_utils"
	specs "github.com/drpcorg/public/pkg/methods"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestUnaryRequestProcessorSubMethodThenError(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	upSupervisor := mocks.NewUpstreamSupervisorMock()
	strategy := mocks.NewMockStrategy()
	chain := chains.ALEPHZERO
	jsonBody := protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: "eth_subscribe"}
	request := protocol.NewUpstreamJsonRpcRequest("223", jsonBody, false, "")

	processor := flow.NewUnaryRequestProcessor(chain, upSupervisor)
	response := processor.ProcessRequest(context.Background(), strategy, request)

	assert.IsType(t, &flow.UnaryResponse{}, response)

	unaryRespWrapper := response.(*flow.UnaryResponse).ResponseWrapper

	upSupervisor.AssertNotCalled(t, "GetExecutor")
	upSupervisor.AssertNotCalled(t, "GetUpstream")
	strategy.AssertNotCalled(t, "SelectUpstream")

	assert.Equal(t, flow.NoUpstream, unaryRespWrapper.UpstreamId)
	assert.Equal(t, "223", unaryRespWrapper.RequestId)
	assert.True(t, unaryRespWrapper.Response.HasError())
	assert.Equal(t, protocol.ResponseErrorWithData(400, "client error - unable to process a subscription request eth_subscribe", nil), unaryRespWrapper.Response.GetError())
}

func TestUnaryRequestProcessorCantGetUpstreamThenError(t *testing.T) {
	upSupervisor := mocks.NewUpstreamSupervisorMock()
	strategy := mocks.NewMockStrategy()
	chain := chains.POLYGON
	err := errors.New("selection error")
	jsonBody := protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: "eth_call"}
	request := protocol.NewUpstreamJsonRpcRequest("223", jsonBody, false, "")

	upSupervisor.On("GetExecutor").Return(test_utils.CreateExecutor())
	strategy.On("SelectUpstream", request).Return("", err)

	processor := flow.NewUnaryRequestProcessor(chain, upSupervisor)
	response := processor.ProcessRequest(context.Background(), strategy, request)

	assert.IsType(t, &flow.UnaryResponse{}, response)

	unaryRespWrapper := response.(*flow.UnaryResponse).ResponseWrapper

	upSupervisor.AssertNotCalled(t, "GetUpstream", mock.Anything)
	upSupervisor.AssertExpectations(t)
	strategy.AssertExpectations(t)

	assert.Equal(t, flow.NoUpstream, unaryRespWrapper.UpstreamId)
	assert.Equal(t, "223", unaryRespWrapper.RequestId)
	assert.True(t, unaryRespWrapper.Response.HasError())
	assert.Equal(t, protocol.ResponseErrorWithData(500, "internal server error: selection error", nil), unaryRespWrapper.Response.GetError())
}

func TestUnaryRequestProcessorNoConnectorThenError(t *testing.T) {
	upSupervisor := mocks.NewUpstreamSupervisorMock()
	strategy := mocks.NewMockStrategy()
	apiConnector := mocks.NewConnectorMockWithType(specs.RestConnector)
	chain := chains.POLYGON
	upstream := test_utils.TestEvmUpstream(apiConnector, upConfig(), mocks.NewMethodsMock(), nil)
	jsonBody := protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: "eth_call"}
	request := protocol.NewUpstreamJsonRpcRequest("223", jsonBody, false, "")

	upSupervisor.On("GetExecutor").Return(test_utils.CreateExecutor())
	strategy.On("SelectUpstream", request).Return("id", nil)
	upSupervisor.On("GetUpstream", "id").Return(upstream)

	processor := flow.NewUnaryRequestProcessor(chain, upSupervisor)
	response := processor.ProcessRequest(context.Background(), strategy, request)

	assert.IsType(t, &flow.UnaryResponse{}, response)

	unaryRespWrapper := response.(*flow.UnaryResponse).ResponseWrapper

	upSupervisor.AssertExpectations(t)
	strategy.AssertExpectations(t)

	assert.Equal(t, flow.NoUpstream, unaryRespWrapper.UpstreamId)
	assert.Equal(t, "223", unaryRespWrapper.RequestId)
	assert.True(t, unaryRespWrapper.Response.HasError())
	assert.Equal(t, protocol.ResponseErrorWithData(protocol.NoApiConnectors, "no suitable api connectors to process method eth_call", nil), unaryRespWrapper.Response.GetError())
}

func upConfig() *config.Upstream {
	return &config.Upstream{
		Id:           "id",
		PollInterval: 10 * time.Millisecond,
		Options:      &chains.Options{InternalTimeout: 5 * time.Second},
	}
}

type RequestProcessorMock struct {
	mock.Mock
}

func (r *RequestProcessorMock) ProcessRequest(ctx context.Context, upstreamStrategy flow.UpstreamStrategy, request protocol.RequestHolder) flow.ProcessedResponse {
	args := r.Called(ctx, upstreamStrategy, request)
	return args.Get(0).(flow.ProcessedResponse)
}

func NewRequestProcessorMock() *RequestProcessorMock {
	return &RequestProcessorMock{}
}

// An upstream selected by the strategy can be removed by a reload before the request is
// sent; that attempt fails like a missing upstream instead of panicking.
func TestUnaryRequestProcessorUpstreamRemovedAfterSelectionThenError(t *testing.T) {
	upSupervisor := mocks.NewUpstreamSupervisorMock()
	strategy := mocks.NewMockStrategy()
	jsonBody := protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: "eth_call"}
	request := protocol.NewUpstreamJsonRpcRequest("223", jsonBody, false, "")

	upSupervisor.On("GetExecutor").Return(test_utils.CreateExecutor())
	strategy.On("SelectUpstream", request).Return("id", nil)
	upSupervisor.On("GetUpstream", "id").Return(nil)

	processor := flow.NewUnaryRequestProcessor(chains.POLYGON, upSupervisor)
	response := processor.ProcessRequest(context.Background(), strategy, request)

	unaryRespWrapper := response.(*flow.UnaryResponse).ResponseWrapper
	assert.Equal(t, flow.NoUpstream, unaryRespWrapper.UpstreamId)
	assert.True(t, unaryRespWrapper.Response.HasError())
	assert.Equal(t, protocol.NoAvailableUpstreamsError(), unaryRespWrapper.Response.GetError())
}

// failsafeFixture is two upstreams behind a mocked supervisor, and a strategy
// that hands them out in order: id1 on its first selection, id2 on its second.
type failsafeFixture struct {
	supervisor *mocks.UpstreamSupervisorMock
	strategy   *mocks.MockStrategy
	first      *mocks.ConnectorMock
	second     *mocks.ConnectorMock
	request    protocol.RequestHolder
}

func newFailsafeFixture(
	executor *resilience.PolicyExecutor[*protocol.ResponseHolderWrapper],
	overrides protocol.ConfigOverrides,
) *failsafeFixture {
	specs_utils.LoadMethodSpecs()
	fixture := &failsafeFixture{
		supervisor: mocks.NewUpstreamSupervisorMock(),
		strategy:   mocks.NewMockStrategy(),
		first:      mocks.NewConnectorMockWithType(specs.JsonRpcConnector),
		second:     mocks.NewConnectorMockWithType(specs.JsonRpcConnector),
		request:    protocol.NewUpstreamJsonRpcRequest("223", protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: "eth_call"}, false, "eth"),
	}
	fixture.request.RequestOptions().SetConfigOverrides(overrides)

	fixture.supervisor.On("GetExecutor").Return(executor)
	fixture.supervisor.On("GetUpstream", "id1").Return(failsafeUpstream("id1", fixture.first)).Maybe()
	fixture.supervisor.On("GetUpstream", "id2").Return(failsafeUpstream("id2", fixture.second)).Maybe()
	fixture.strategy.On("SelectUpstream", fixture.request).Return("id1", nil).Once()
	fixture.strategy.On("SelectUpstream", fixture.request).Return("id2", nil).Once()

	return fixture
}

func (f *failsafeFixture) process() *protocol.ResponseHolderWrapper {
	processor := flow.NewUnaryRequestProcessor(chains.ETHEREUM, f.supervisor)
	response := processor.ProcessRequest(context.Background(), f.strategy, f.request)
	return response.(*flow.UnaryResponse).ResponseWrapper
}

func failsafeUpstream(id string, connector connectors.ApiConnector) *upstreams.GenericUpstream {
	return upstreams.NewGenericUpstreamWithParams(upstreams.GenericUpstreamParams{
		Id:         id,
		Chain:      chains.ETHEREUM,
		Connectors: []connectors.ApiConnector{connector},
		Config:     &config.Upstream{Id: id, PollInterval: 10 * time.Millisecond, Options: &chains.Options{InternalTimeout: 5 * time.Second}},
		Index:      "00012",
		State:      protocol.DefaultUpstreamState(mocks.NewMethodsMock(), mapset.NewThreadUnsafeSet[protocol.Cap](), "00012", nil, nil),
	})
}

func retryableReply() *protocol.ReplyError {
	return protocol.NewReplyError("223", protocol.ServerError(), protocol.JsonRpc, protocol.PartialFailure)
}

func okReply() protocol.ResponseHolder {
	return protocol.NewSimpleHttpUpstreamResponse("223", []byte(`"0x1"`), protocol.JsonRpc)
}

func retryExecutor() *resilience.PolicyExecutor[*protocol.ResponseHolderWrapper] {
	return resilience.NewFlowPolicyExecutor(&config.FailsafeConfig{RetryConfig: &config.RetryConfig{Attempts: 3}})
}

func hedgeExecutor(delay time.Duration) *resilience.PolicyExecutor[*protocol.ResponseHolderWrapper] {
	return resilience.NewFlowPolicyExecutor(&config.FailsafeConfig{HedgeConfig: &config.HedgeConfig{Delay: delay, Count: 1}})
}

func TestUnaryRequestProcessorRetriesOnAnotherUpstream(t *testing.T) {
	fixture := newFailsafeFixture(retryExecutor(), protocol.ConfigOverrides{})
	fixture.first.On("SendRequest", mock.Anything, fixture.request).Return(retryableReply())
	fixture.second.On("SendRequest", mock.Anything, fixture.request).Return(okReply())

	wrapper := fixture.process()

	assert.Equal(t, "id2", wrapper.UpstreamId)
	assert.False(t, wrapper.Response.HasError())
	fixture.strategy.AssertNumberOfCalls(t, "SelectUpstream", 2)
}

func TestUnaryRequestProcessorSkipRetryReturnsFirstAnswer(t *testing.T) {
	fixture := newFailsafeFixture(retryExecutor(), protocol.ConfigOverrides{SkipRetry: true})
	fixture.first.On("SendRequest", mock.Anything, fixture.request).Return(retryableReply())
	fixture.second.On("SendRequest", mock.Anything, fixture.request).Return(okReply()).Maybe()

	wrapper := fixture.process()

	assert.Equal(t, "id1", wrapper.UpstreamId)
	assert.Equal(t, protocol.ServerError(), wrapper.Response.GetError())
	fixture.strategy.AssertNumberOfCalls(t, "SelectUpstream", 1)
	fixture.second.AssertNotCalled(t, "SendRequest", mock.Anything, mock.Anything)
}

func TestUnaryRequestProcessorHedgesSlowUpstream(t *testing.T) {
	fixture := newFailsafeFixture(hedgeExecutor(50*time.Millisecond), protocol.ConfigOverrides{})
	fixture.first.On("SendRequest", mock.Anything, fixture.request).Return(okReply()).After(400 * time.Millisecond)
	fixture.second.On("SendRequest", mock.Anything, fixture.request).Return(okReply())

	wrapper := fixture.process()

	assert.Equal(t, "id2", wrapper.UpstreamId)
	assert.False(t, wrapper.Response.HasError())
}

// The hedge cancels the attempt that lost, and the cancel must reach its request: a request
// left running keeps its upstream connection, and the node, busy for an answer nobody reads.
func TestUnaryRequestProcessorHedgeCancelsTheLosingRequest(t *testing.T) {
	fixture := newFailsafeFixture(hedgeExecutor(50*time.Millisecond), protocol.ConfigOverrides{})
	lost := make(chan error, 1)
	fixture.first.On("SendRequest", mock.Anything, fixture.request).
		Run(func(args mock.Arguments) {
			ctx := args.Get(0).(context.Context)
			select {
			case <-ctx.Done():
				lost <- ctx.Err()
			case <-time.After(time.Second):
				lost <- nil
			}
		}).
		Return(okReply())
	fixture.second.On("SendRequest", mock.Anything, fixture.request).Return(okReply())

	wrapper := fixture.process()

	assert.Equal(t, "id2", wrapper.UpstreamId)
	assert.ErrorIs(t, <-lost, context.Canceled, "the losing request was not cancelled")
}

// The attempt whose answer is returned must stay alive after the processor has returned: a
// streamed body is still being read then, on that attempt's context.
func TestUnaryRequestProcessorKeepsTheReturnedAttemptAlive(t *testing.T) {
	tests := []struct {
		name     string
		executor *resilience.PolicyExecutor[*protocol.ResponseHolderWrapper]
		slow     bool // the first upstream is slow, so the hedged copy answers
		expected string
	}{
		{name: "no policies", executor: test_utils.CreateExecutor(), expected: "id1"},
		{name: "hedge that does not fire", executor: hedgeExecutor(time.Second), expected: "id1"},
		{name: "hedged copy answers", executor: hedgeExecutor(50 * time.Millisecond), slow: true, expected: "id2"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fixture := newFailsafeFixture(test.executor, protocol.ConfigOverrides{})
			sent := map[string]context.Context{}
			var mu sync.Mutex
			capture := func(id string) func(mock.Arguments) {
				return func(args mock.Arguments) {
					mu.Lock()
					defer mu.Unlock()
					sent[id] = args.Get(0).(context.Context)
				}
			}
			first := fixture.first.On("SendRequest", mock.Anything, fixture.request).Run(capture("id1")).Return(okReply())
			if test.slow {
				first.After(400 * time.Millisecond)
			}
			fixture.second.On("SendRequest", mock.Anything, fixture.request).Run(capture("id2")).Return(okReply()).Maybe()

			wrapper := fixture.process()

			require.Equal(t, test.expected, wrapper.UpstreamId)
			mu.Lock()
			defer mu.Unlock()
			require.NotNil(t, sent[test.expected])
			assert.NoError(t, sent[test.expected].Err())
		})
	}
}

func TestUnaryRequestProcessorSkipHedgeWaitsForFirst(t *testing.T) {
	fixture := newFailsafeFixture(hedgeExecutor(50*time.Millisecond), protocol.ConfigOverrides{SkipHedge: true})
	fixture.first.On("SendRequest", mock.Anything, fixture.request).Return(okReply()).After(150 * time.Millisecond)
	fixture.second.On("SendRequest", mock.Anything, fixture.request).Return(okReply()).Maybe()

	wrapper := fixture.process()

	assert.Equal(t, "id1", wrapper.UpstreamId)
	assert.False(t, wrapper.Response.HasError())
	fixture.strategy.AssertNumberOfCalls(t, "SelectUpstream", 1)
}

func TestUnaryRequestProcessorSkipHedgeKeepsRetry(t *testing.T) {
	executor := resilience.NewFlowPolicyExecutor(&config.FailsafeConfig{
		HedgeConfig: &config.HedgeConfig{Delay: time.Second, Count: 1},
		RetryConfig: &config.RetryConfig{Attempts: 3},
	})
	fixture := newFailsafeFixture(executor, protocol.ConfigOverrides{SkipHedge: true})
	fixture.first.On("SendRequest", mock.Anything, fixture.request).Return(retryableReply())
	fixture.second.On("SendRequest", mock.Anything, fixture.request).Return(okReply())

	wrapper := fixture.process()

	assert.Equal(t, "id2", wrapper.UpstreamId)
	assert.False(t, wrapper.Response.HasError())
}

func TestUnaryRequestProcessorSkipsWithoutConfiguredPolicies(t *testing.T) {
	fixture := newFailsafeFixture(test_utils.CreateExecutor(), protocol.ConfigOverrides{SkipRetry: true, SkipHedge: true})
	fixture.first.On("SendRequest", mock.Anything, fixture.request).Return(okReply())

	wrapper := fixture.process()

	assert.Equal(t, "id1", wrapper.UpstreamId)
	assert.False(t, wrapper.Response.HasError())
}

func TestUnaryRequestProcessorRetriesPastTruncatedSolanaLogs(t *testing.T) {
	specs_utils.LoadMethodSpecs()
	supervisor := mocks.NewUpstreamSupervisorMock()
	strategy := mocks.NewMockStrategy()
	truncating := mocks.NewConnectorMockWithType(specs.JsonRpcConnector)
	full := mocks.NewConnectorMockWithType(specs.JsonRpcConnector)
	request := protocol.NewUpstreamJsonRpcRequest("223", protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: "getTransaction"}, false, "solana")

	supervisor.On("GetExecutor").Return(retryExecutor())
	supervisor.On("GetUpstream", "id1").Return(solanaUpstream("id1", truncating))
	supervisor.On("GetUpstream", "id2").Return(solanaUpstream("id2", full))
	strategy.On("SelectUpstream", request).Return("id1", nil).Once()
	strategy.On("SelectUpstream", request).Return("id2", nil).Once()
	truncating.On("SendRequest", mock.Anything, request).
		Return(protocol.NewSimpleHttpUpstreamResponse("223", []byte(`{"meta":{"logMessages":["Program log: a","Log truncated","Program log: b"]}}`), protocol.JsonRpc))
	full.On("SendRequest", mock.Anything, request).
		Return(protocol.NewSimpleHttpUpstreamResponse("223", []byte(`{"meta":{"logMessages":["Program log: a","Program log: b"]}}`), protocol.JsonRpc))

	response := flow.NewUnaryRequestProcessor(chains.SOLANA, supervisor).ProcessRequest(context.Background(), strategy, request)

	wrapper := response.(*flow.UnaryResponse).ResponseWrapper
	assert.Equal(t, "id2", wrapper.UpstreamId)
	assert.False(t, wrapper.Response.HasError())
}

func solanaUpstream(id string, connector connectors.ApiConnector) *upstreams.GenericUpstream {
	return upstreams.NewGenericUpstreamWithParams(upstreams.GenericUpstreamParams{
		Id:         id,
		Chain:      chains.SOLANA,
		Connectors: []connectors.ApiConnector{connector},
		Config:     &config.Upstream{Id: id, PollInterval: 10 * time.Millisecond, Options: &chains.Options{InternalTimeout: 5 * time.Second}},
		Index:      "00012",
		State:      protocol.DefaultUpstreamState(mocks.NewMethodsMock(), mapset.NewThreadUnsafeSet[protocol.Cap](), "00012", nil, nil),
	})
}
