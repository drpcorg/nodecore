package flow_test

import (
	"context"
	"testing"
	"time"

	mapset "github.com/deckarep/golang-set/v2"
	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams"
	"github.com/drpcorg/nodecore/internal/upstreams/flow"
	"github.com/drpcorg/nodecore/internal/upstreams/fork_choice"
	"github.com/drpcorg/nodecore/internal/upstreams/methods"
	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/nodecore/pkg/test_utils"
	"github.com/drpcorg/nodecore/pkg/test_utils/mocks"
	"github.com/drpcorg/nodecore/pkg/test_utils/specs_utils"
	specs "github.com/drpcorg/public/pkg/methods"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNoopIntegrityHandler(t *testing.T) {
	handler := flow.NewNoopIntegrityHandler()

	result := handler.CanBeProcessed(context.Background(), nil)
	assert.False(t, result)

	shouldSentReq, ups, block := handler.HandleResponse(context.Background(), nil, nil, nil)
	assert.False(t, shouldSentReq)
	assert.Nil(t, ups)
	assert.Nil(t, block)
}

func TestHandlersProcessed(t *testing.T) {

	tests := []struct {
		name    string
		result  bool
		method  string
		handler flow.IntegrityHandler
	}{
		{
			name:    "success blockNumber processed",
			result:  true,
			method:  specs.EthBlockNumber,
			handler: flow.NewEthBlockNumberIntegrityHandler(),
		},
		{
			name:    "failure blockNumber processed",
			result:  false,
			method:  "other",
			handler: flow.NewEthBlockNumberIntegrityHandler(),
		},
		{
			name:    "success getBlockByNumber processed",
			result:  true,
			method:  specs.EthGetBlockByNumber,
			handler: flow.NewEthGetBlockByNumberIntegrityHandler(),
		},
		{
			name:    "failure getBlockByNumber processed",
			result:  false,
			method:  "other",
			handler: flow.NewEthGetBlockByNumberIntegrityHandler(),
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(te *testing.T) {
			req, _ := protocol.NewInternalUpstreamJsonRpcRequest(test.method, nil, chains.ETHEREUM)
			result := test.handler.CanBeProcessed(context.Background(), req)
			assert.Equal(te, test.result, result)
		})
	}
}

func TestEthBlockNumberIntegrityHandlerNotHandledIfError(t *testing.T) {
	tests := []struct {
		name    string
		handler flow.IntegrityHandler
		method  string
	}{
		{
			name:    "error blockNumber",
			handler: flow.NewEthBlockNumberIntegrityHandler(),
			method:  specs.EthBlockNumber,
		},
		{
			name:    "error getBlockByNumber",
			handler: flow.NewEthGetBlockByNumberIntegrityHandler(),
			method:  specs.EthGetBlockByNumber,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(te *testing.T) {
			respErr := protocol.NoAvailableUpstreamsError()
			req, _ := protocol.NewInternalUpstreamJsonRpcRequest(test.method, nil, chains.ETHEREUM)
			response := protocol.NewPartialFailure(req, respErr)
			respWrapper := &protocol.ResponseHolderWrapper{Response: response}

			shouldSentReq, ups, block := test.handler.HandleResponse(context.Background(), nil, req, respWrapper)
			assert.False(t, shouldSentReq)
			assert.Nil(t, ups)
			assert.Nil(t, block)
		})
	}
}

func TestEthBlockNumberIntegrityHandlerNotHandledIfCantParseNumber(t *testing.T) {
	req, _ := protocol.NewInternalUpstreamJsonRpcRequest(specs.EthBlockNumber, nil, chains.ETHEREUM)
	response := protocol.NewSimpleHttpUpstreamResponse("22", []byte("false"), protocol.JsonRpc)
	respWrapper := &protocol.ResponseHolderWrapper{Response: response}
	handler := flow.NewEthBlockNumberIntegrityHandler()

	shouldSentReq, ups, block := handler.HandleResponse(context.Background(), nil, req, respWrapper)
	assert.False(t, shouldSentReq)
	assert.Nil(t, ups)
	assert.Nil(t, block)
}

func TestEthBlockNumberIntegrityHandlerResponseBlockIsGreaterThanHead(t *testing.T) {
	chainSupervisor, newMethods := createChainSupervisor()
	go chainSupervisor.Start()
	publishEventsWithHeads(t, chainSupervisor, test_utils.CreateEvent("id", protocol.Available, protocol.NewBlockWithHeight(100), newMethods))

	req, _ := protocol.NewInternalUpstreamJsonRpcRequest(specs.EthBlockNumber, nil, chains.ETHEREUM)
	response := protocol.NewSimpleHttpUpstreamResponse("22", []byte(`"0x1111"`), protocol.JsonRpc)
	respWrapper := &protocol.ResponseHolderWrapper{Response: response}
	handler := flow.NewEthBlockNumberIntegrityHandler()

	shouldSentReq, ups, block := handler.HandleResponse(context.Background(), chainSupervisor, req, respWrapper)
	assert.False(t, shouldSentReq)
	assert.Nil(t, ups)
	assert.Equal(t, flow.NewHeadBlock(4369), block)
}

func TestEthBlockNumberIntegrityHandlerShouldSentRequest(t *testing.T) {
	chainSupervisor, newMethods := createChainSupervisor()
	go chainSupervisor.Start()
	publishEventsWithHeads(
		t,
		chainSupervisor,
		test_utils.CreateEvent("22", protocol.Available, protocol.NewBlockWithHeight(5), newMethods),
		test_utils.CreateEvent("100", protocol.Available, protocol.NewBlockWithHeight(4), newMethods),
		test_utils.CreateEvent("23", protocol.Available, protocol.NewBlockWithHeight(108), newMethods),
		test_utils.CreateEvent("25", protocol.Available, protocol.NewBlockWithHeight(150), newMethods),
	)

	req, _ := protocol.NewInternalUpstreamJsonRpcRequest(specs.EthBlockNumber, nil, chains.ETHEREUM)
	response := protocol.NewSimpleHttpUpstreamResponse("22", []byte(`"0x5"`), protocol.JsonRpc)
	respWrapper := &protocol.ResponseHolderWrapper{Response: response, UpstreamId: "22"}
	handler := flow.NewEthBlockNumberIntegrityHandler()

	shouldSentReq, ups, block := handler.HandleResponse(context.Background(), chainSupervisor, req, respWrapper)
	assert.True(t, shouldSentReq)
	assert.Equal(t, []string{"25", "23"}, ups)
	assert.Nil(t, block)
}

func TestEthBlockNumberIntegrityHandlerNoUpstreams(t *testing.T) {
	chainSupervisor, newMethods := createChainSupervisor()
	go chainSupervisor.Start()
	publishEventsWithHeads(t, chainSupervisor, test_utils.CreateEvent("22", protocol.Available, protocol.NewBlockWithHeight(100), newMethods))

	req, _ := protocol.NewInternalUpstreamJsonRpcRequest(specs.EthBlockNumber, nil, chains.ETHEREUM)
	response := protocol.NewSimpleHttpUpstreamResponse("22", []byte(`"0x5"`), protocol.JsonRpc)
	respWrapper := &protocol.ResponseHolderWrapper{Response: response, UpstreamId: "22"}
	handler := flow.NewEthBlockNumberIntegrityHandler()

	shouldSentReq, ups, block := handler.HandleResponse(context.Background(), chainSupervisor, req, respWrapper)
	assert.True(t, shouldSentReq)
	assert.Equal(t, []string{}, ups)
	assert.Nil(t, block)
}

func TestEthGetBlockByNumberIntegrityHandlerNumberFieldErrors(t *testing.T) {
	tests := []struct {
		name string
		body []byte
	}{
		{
			name: "no number",
			body: []byte(`{"key": "value"}`),
		},
		{
			name: "no string value",
			body: []byte(`{"number": false}`),
		},
		{
			name: "incorrect number",
			body: []byte(`{"number": "wrong"}`),
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(te *testing.T) {
			req, _ := protocol.NewInternalUpstreamJsonRpcRequest(specs.EthGetBlockByNumber, nil, chains.ETHEREUM)
			response := protocol.NewSimpleHttpUpstreamResponse("22", test.body, protocol.JsonRpc)
			respWrapper := &protocol.ResponseHolderWrapper{Response: response, UpstreamId: "22"}
			handler := flow.NewEthGetBlockByNumberIntegrityHandler()

			shouldSentReq, ups, block := handler.HandleResponse(context.Background(), nil, req, respWrapper)
			assert.False(t, shouldSentReq)
			assert.Nil(t, ups)
			assert.Nil(t, block)
		})
	}
}

func TestEthGetBlockByNumberIntegrityHandlerLatestResponseBlockIsGreaterThanHead(t *testing.T) {
	tests := []struct {
		name   string
		events func(newMethods methods.Methods) []protocol.UpstreamEvent
		param  string
		block  flow.IntegrityBlock
	}{
		{
			name: "latest is greater than head",
			events: func(newMethods methods.Methods) []protocol.UpstreamEvent {
				return []protocol.UpstreamEvent{
					test_utils.CreateEvent("id", protocol.Available, protocol.NewBlockWithHeight(100), newMethods),
				}
			},
			param: "latest",
			block: flow.NewHeadBlock(4369),
		},
		{
			name: "finalized is greater than current finalization",
			events: func(newMethods methods.Methods) []protocol.UpstreamEvent {
				blockInfo := protocol.NewBlockInfo()
				blockInfo.AddBlock(protocol.NewBlockWithHeight(100), protocol.FinalizedBlock)
				return []protocol.UpstreamEvent{
					test_utils.CreateEventWithBlockData("id", protocol.Available, protocol.NewBlockWithHeight(100), newMethods, blockInfo),
				}
			},
			param: "finalized",
			block: flow.NewFinalizedBlock(4369),
		},
		{
			name: "finalized is greater than current finalization without blockInfo",
			events: func(newMethods methods.Methods) []protocol.UpstreamEvent {
				return []protocol.UpstreamEvent{
					test_utils.CreateEvent("id", protocol.Available, protocol.NewBlockWithHeight(100), newMethods),
				}
			},
			param: "finalized",
			block: flow.NewFinalizedBlock(4369),
		},
	}

	specs_utils.LoadMethodSpecs()

	spec := specs.GetSpecMethod("eth", specs.EthGetBlockByNumber)

	for _, test := range tests {
		t.Run(test.name, func(te *testing.T) {
			chainSupervisor, newMethods := createChainSupervisor()
			go chainSupervisor.Start()
			publishEventsWithHeads(te, chainSupervisor, test.events(newMethods)...)

			req, _ := protocol.NewUpstreamJsonRpcRequestWithSpecMethod(specs.EthGetBlockByNumber, []any{test.param, false}, spec)
			response := protocol.NewSimpleHttpUpstreamResponse("22", []byte(`{"number": "0x1111"}`), protocol.JsonRpc)
			respWrapper := &protocol.ResponseHolderWrapper{Response: response}
			handler := flow.NewEthGetBlockByNumberIntegrityHandler()

			shouldSentReq, ups, block := handler.HandleResponse(context.Background(), chainSupervisor, req, respWrapper)
			assert.False(t, shouldSentReq)
			assert.Nil(t, ups)
			assert.Equal(t, test.block, block)
		})
	}
}

func TestEthGetBlockByNumberIntegrityHandlerShouldSentRequest(t *testing.T) {
	tests := []struct {
		name  string
		evens func(newMethods methods.Methods) []protocol.UpstreamEvent
		param string
	}{
		{
			name: "latest",
			evens: func(newMethods methods.Methods) []protocol.UpstreamEvent {
				return []protocol.UpstreamEvent{
					test_utils.CreateEvent("100", protocol.Available, protocol.NewBlockWithHeight(4), newMethods),
					test_utils.CreateEvent("22", protocol.Available, protocol.NewBlockWithHeight(5), newMethods),
					test_utils.CreateEvent("23", protocol.Available, protocol.NewBlockWithHeight(108), newMethods),
					test_utils.CreateEvent("25", protocol.Available, protocol.NewBlockWithHeight(150), newMethods),
				}
			},
			param: "latest",
		},
		{
			name: "finalized",
			evens: func(newMethods methods.Methods) []protocol.UpstreamEvent {
				blockInfo1 := protocol.NewBlockInfo()
				blockInfo1.AddBlock(protocol.NewBlockWithHeight(4), protocol.FinalizedBlock)
				blockInfo2 := protocol.NewBlockInfo()
				blockInfo2.AddBlock(protocol.NewBlockWithHeight(5), protocol.FinalizedBlock)
				blockInfo3 := protocol.NewBlockInfo()
				blockInfo3.AddBlock(protocol.NewBlockWithHeight(108), protocol.FinalizedBlock)
				blockInfo4 := protocol.NewBlockInfo()
				blockInfo4.AddBlock(protocol.NewBlockWithHeight(150), protocol.FinalizedBlock)
				return []protocol.UpstreamEvent{
					test_utils.CreateEventWithBlockData("100", protocol.Available, protocol.NewBlockWithHeight(4), newMethods, blockInfo1),
					test_utils.CreateEventWithBlockData("22", protocol.Available, protocol.NewBlockWithHeight(5), newMethods, blockInfo2),
					test_utils.CreateEventWithBlockData("23", protocol.Available, protocol.NewBlockWithHeight(108), newMethods, blockInfo3),
					test_utils.CreateEventWithBlockData("25", protocol.Available, protocol.NewBlockWithHeight(150), newMethods, blockInfo4),
				}
			},
			param: "finalized",
		},
	}

	specs_utils.LoadMethodSpecs()

	spec := specs.GetSpecMethod("eth", specs.EthGetBlockByNumber)

	for _, test := range tests {
		t.Run(test.name, func(te *testing.T) {
			chainSupervisor, newMethods := createChainSupervisor()
			go chainSupervisor.Start()
			publishEventsWithHeads(te, chainSupervisor, test.evens(newMethods)...)

			req, _ := protocol.NewUpstreamJsonRpcRequestWithSpecMethod(specs.EthGetBlockByNumber, []any{test.param, false}, spec)
			response := protocol.NewSimpleHttpUpstreamResponse("22", []byte(`{"number": "0x15"}`), protocol.JsonRpc)
			respWrapper := &protocol.ResponseHolderWrapper{Response: response, UpstreamId: "22"}
			handler := flow.NewEthGetBlockByNumberIntegrityHandler()

			shouldSentReq, ups, block := handler.HandleResponse(context.Background(), chainSupervisor, req, respWrapper)
			assert.True(t, shouldSentReq)
			assert.Equal(t, []string{"25", "23"}, ups)
			assert.Nil(t, block)
		})
	}
}

func TestEthGetBlockByNumberIntegrityHandlerNumberTag(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	spec := specs.GetSpecMethod("eth", specs.EthGetBlockByNumber)

	chainSupervisor, newMethods := createChainSupervisor()
	go chainSupervisor.Start()
	publishEventsWithHeads(
		t,
		chainSupervisor,
		test_utils.CreateEvent("22", protocol.Available, protocol.NewBlockWithHeight(5), newMethods),
		test_utils.CreateEvent("23", protocol.Available, protocol.NewBlockWithHeight(108), newMethods),
		test_utils.CreateEvent("25", protocol.Available, protocol.NewBlockWithHeight(150), newMethods),
	)

	req, _ := protocol.NewUpstreamJsonRpcRequestWithSpecMethod(specs.EthBlockNumber, []any{"0x1555", false}, spec)
	response := protocol.NewSimpleHttpUpstreamResponse("22", []byte(`{"number": "0x1555"}`), protocol.JsonRpc)
	respWrapper := &protocol.ResponseHolderWrapper{Response: response, UpstreamId: "22"}
	handler := flow.NewEthGetBlockByNumberIntegrityHandler()

	shouldSentReq, ups, block := handler.HandleResponse(context.Background(), chainSupervisor, req, respWrapper)
	assert.False(t, shouldSentReq)
	assert.Nil(t, ups)
	assert.Equal(t, flow.NewHeadBlock(5461), block)
}

func createChainSupervisor() (upstreams.ChainSupervisor, methods.Methods) {
	chainSupervisor := upstreams.NewGenericChainSupervisor(context.Background(), chains.ARBITRUM, fork_choice.NewHeightForkChoice, nil, false, nil)
	methodsMock := mocks.NewMethodsMock()
	methodsMock.On("GetSupportedMethods").Return(mapset.NewThreadUnsafeSet[string]("method"))

	return chainSupervisor, methodsMock
}

// publishEventsWithHeads publishes every state event followed by the head it carries, and
// returns once the chain supervisor has handled all of them.
//
// The supervisor handles events in the order they are published, so the last one is the
// signal: when its head has become the chain's head, everything before it is handled too.
// That is why the last event must carry a head above all the others.
func publishEventsWithHeads(t *testing.T, chainSupervisor upstreams.ChainSupervisor, events ...protocol.UpstreamEvent) {
	t.Helper()
	require.NotEmpty(t, events)

	var lastHead uint64
	for index, event := range events {
		stateEvent, ok := event.EventType.(*protocol.StateUpstreamEvent)
		require.True(t, ok, "only state events are supported")
		head := stateEvent.State.HeadData.Height
		if index == len(events)-1 {
			require.Greater(t, head, lastHead, "the last event must carry the highest head")
		}
		lastHead = max(lastHead, head)

		chainSupervisor.PublishUpstreamEvent(event)
		chainSupervisor.PublishUpstreamEvent(protocol.UpstreamEvent{
			Id: event.Id,
			EventType: &protocol.HeadUpstreamEvent{
				Status: stateEvent.State.Status,
				Head:   stateEvent.State.HeadData,
			},
		})
	}

	require.Eventually(t, func() bool {
		return chainSupervisor.GetChainState().HeadData.Head.Height == lastHead
	}, 5*time.Second, time.Millisecond, "the chain supervisor did not handle the published events")
}
