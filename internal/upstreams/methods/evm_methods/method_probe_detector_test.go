package evm_methods_test

import (
	"context"
	"testing"
	"time"

	mapset "github.com/deckarep/golang-set/v2"
	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams/methods/evm_methods"
	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/nodecore/pkg/test_utils/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestMethodProbeDetectorStripsAbsentMethod(t *testing.T) {
	connector := mocks.NewConnectorMock()
	connector.
		On("SendRequest", mock.Anything, mock.MatchedBy(requestFor("trace_callMany"))).
		Return(protocol.NewReplyError("1", protocol.ResponseErrorWithMessage("the method trace_callMany does not exist/is not available"), protocol.JsonRpc, protocol.TotalFailure)).
		Once()

	detector := evm_methods.NewMethodProbeDetector(
		"upstream-1", chains.ETHEREUM, connector, time.Second,
		mapset.NewThreadUnsafeSet[string]("trace_callMany"),
	)

	unsupported := detector.DetectUnsupported(context.Background())

	assert.True(t, mapset.NewThreadUnsafeSet[string]("trace_callMany").Equal(unsupported))
}

func TestMethodProbeDetectorKeepsMethodThatRejectsParams(t *testing.T) {
	connector := mocks.NewConnectorMock()
	connector.
		On("SendRequest", mock.Anything, mock.MatchedBy(requestFor("trace_callMany"))).
		Return(protocol.NewReplyError("1", protocol.ResponseErrorWithMessage("missing value for required argument 0"), protocol.JsonRpc, protocol.TotalFailure)).
		Once()

	detector := evm_methods.NewMethodProbeDetector(
		"upstream-1", chains.ETHEREUM, connector, time.Second,
		mapset.NewThreadUnsafeSet[string]("trace_callMany"),
	)

	unsupported := detector.DetectUnsupported(context.Background())

	assert.True(t, unsupported.IsEmpty(), "a params complaint proves the method exists")
}

func TestMethodProbeDetectorNilWhenNothingWasEverLearned(t *testing.T) {
	connector := mocks.NewConnectorMock()
	connector.
		On("SendRequest", mock.Anything, mock.MatchedBy(requestFor("trace_callMany"))).
		Return(protocol.NewReplyError("1", protocol.ResponseErrorWithMessage("connection reset by peer"), protocol.JsonRpc, protocol.TotalFailure)).
		Once()

	detector := evm_methods.NewMethodProbeDetector(
		"upstream-1", chains.ETHEREUM, connector, time.Second,
		mapset.NewThreadUnsafeSet[string]("trace_callMany"),
	)

	unsupported := detector.DetectUnsupported(context.Background())

	assert.Nil(t, unsupported, "a transient failure must neither strip a method nor claim everything is supported")
}

func TestMethodProbeDetectorKeepsMethodOnSuccess(t *testing.T) {
	connector := mocks.NewConnectorMock()
	connector.
		On("SendRequest", mock.Anything, mock.MatchedBy(requestFor("eth_getBlockReceipts"))).
		Return(protocol.NewSimpleHttpUpstreamResponse("1", []byte(`[]`), protocol.JsonRpc)).
		Once()

	detector := evm_methods.NewMethodProbeDetector(
		"upstream-1", chains.ETHEREUM, connector, time.Second,
		mapset.NewThreadUnsafeSet[string]("eth_getBlockReceipts"),
	)

	unsupported := detector.DetectUnsupported(context.Background())

	assert.True(t, unsupported.IsEmpty())
}

func TestMethodProbeDetectorProbesEveryMethod(t *testing.T) {
	connector := mocks.NewConnectorMock()
	connector.
		On("SendRequest", mock.Anything, mock.MatchedBy(requestFor("trace_callMany"))).
		Return(protocol.NewReplyError("1", protocol.ResponseErrorWithMessage("Method not found"), protocol.JsonRpc, protocol.TotalFailure)).
		Once()
	connector.
		On("SendRequest", mock.Anything, mock.MatchedBy(requestFor("debug_storageRangeAt"))).
		Return(protocol.NewSimpleHttpUpstreamResponse("1", []byte(`{}`), protocol.JsonRpc)).
		Once()

	detector := evm_methods.NewMethodProbeDetector(
		"upstream-1", chains.ETHEREUM, connector, time.Second,
		mapset.NewThreadUnsafeSet[string]("trace_callMany", "debug_storageRangeAt"),
	)

	unsupported := detector.DetectUnsupported(context.Background())

	assert.True(t, mapset.NewThreadUnsafeSet[string]("trace_callMany").Equal(unsupported))
	connector.AssertExpectations(t)
}

func TestMethodProbeDetectorNoProbesSendsNothing(t *testing.T) {
	connector := mocks.NewConnectorMock()

	detector := evm_methods.NewMethodProbeDetector(
		"upstream-1", chains.ETHEREUM, connector, time.Second,
		mapset.NewThreadUnsafeSet[string](),
	)

	unsupported := detector.DetectUnsupported(context.Background())

	assert.Nil(t, unsupported, "with nothing to ask there is nothing to contribute")
	connector.AssertNotCalled(t, "SendRequest", mock.Anything, mock.Anything)
}

func TestMethodProbeDetectorRetainsAnswersPerProbe(t *testing.T) {
	connector := mocks.NewConnectorMock()
	// Round 1: both answer. Round 2: trace_callMany times out while the other still
	// answers. Losing the retained answer would restore trace_callMany.
	connector.
		On("SendRequest", mock.Anything, mock.MatchedBy(requestFor("trace_callMany"))).
		Return(protocol.NewReplyError("1", protocol.ResponseErrorWithMessage("Method not found"), protocol.JsonRpc, protocol.TotalFailure)).
		Once()
	connector.
		On("SendRequest", mock.Anything, mock.MatchedBy(requestFor("trace_callMany"))).
		Return(protocol.NewReplyError("1", protocol.ResponseErrorWithMessage("connection reset by peer"), protocol.JsonRpc, protocol.TotalFailure)).
		Once()
	connector.
		On("SendRequest", mock.Anything, mock.MatchedBy(requestFor("debug_storageRangeAt"))).
		Return(protocol.NewSimpleHttpUpstreamResponse("1", []byte(`{}`), protocol.JsonRpc)).
		Twice()

	detector := evm_methods.NewMethodProbeDetector(
		"upstream-1", chains.ETHEREUM, connector, time.Second,
		mapset.NewThreadUnsafeSet[string]("trace_callMany", "debug_storageRangeAt"),
	)

	first := detector.DetectUnsupported(context.Background())
	require.True(t, mapset.NewThreadUnsafeSet[string]("trace_callMany").Equal(first), "got %v", first.ToSlice())

	second := detector.DetectUnsupported(context.Background())
	assert.True(t, mapset.NewThreadUnsafeSet[string]("trace_callMany").Equal(second),
		"a probe that could not be reached must keep its last answer; got %v", second.ToSlice())
}

func TestMethodProbeDetectorConclusiveAnswerReplacesTheRetainedOne(t *testing.T) {
	connector := mocks.NewConnectorMock()
	// The node gains the method between rounds, so the retained "absent" must be dropped.
	connector.
		On("SendRequest", mock.Anything, mock.MatchedBy(requestFor("trace_callMany"))).
		Return(protocol.NewReplyError("1", protocol.ResponseErrorWithMessage("Method not found"), protocol.JsonRpc, protocol.TotalFailure)).
		Once()
	connector.
		On("SendRequest", mock.Anything, mock.MatchedBy(requestFor("trace_callMany"))).
		Return(protocol.NewSimpleHttpUpstreamResponse("1", []byte(`[]`), protocol.JsonRpc)).
		Once()

	detector := evm_methods.NewMethodProbeDetector(
		"upstream-1", chains.ETHEREUM, connector, time.Second,
		mapset.NewThreadUnsafeSet[string]("trace_callMany"),
	)

	require.False(t, detector.DetectUnsupported(context.Background()).IsEmpty())
	assert.True(t, detector.DetectUnsupported(context.Background()).IsEmpty(), "a definite answer must replace the retained one")
}

func TestMethodProbeDetectorIgnoresMethodsOutsideTheSpec(t *testing.T) {
	connector := mocks.NewConnectorMock()

	// eth_getBalance is not on the probe list, and trace_callMany is not in this base, so
	// nothing should be asked at all.
	detector := evm_methods.NewMethodProbeDetector(
		"upstream-1", chains.ETHEREUM, connector, time.Second,
		mapset.NewThreadUnsafeSet[string]("eth_getBalance"),
	)

	assert.Nil(t, detector.DetectUnsupported(context.Background()))
	connector.AssertNotCalled(t, "SendRequest", mock.Anything, mock.Anything)
}

// eth_callMany is served by reth and Erigon but not by geth-family or Nethermind nodes,
// and the eth_ module is present on all of them, so the probe is the only thing telling
// them apart. The messages are what base-reth v1.5.0 and geth v1.17 answer to empty params.
func TestMethodProbeDetectorEthCallManyPerClient(t *testing.T) {
	cases := []struct {
		name     string
		err      *protocol.ResponseError
		stripped bool
	}{
		{
			name:     "reth rejects the params, so the method exists",
			err:      protocol.ResponseErrorWithData(protocol.InvalidParams, "Invalid params", "No more params"),
			stripped: false,
		},
		{
			name:     "geth does not have the method",
			err:      protocol.ResponseErrorWithData(protocol.NoSupportedMethod, "the method eth_callMany does not exist/is not available", nil),
			stripped: true,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			connector := mocks.NewConnectorMock()
			connector.
				On("SendRequest", mock.Anything, mock.MatchedBy(requestFor("eth_callMany"))).
				Return(protocol.NewReplyError("1", c.err, protocol.JsonRpc, protocol.TotalFailure)).
				Once()

			detector := evm_methods.NewMethodProbeDetector(
				"upstream-1", chains.ETHEREUM, connector, time.Second,
				mapset.NewThreadUnsafeSet[string]("eth_callMany"),
			)

			unsupported := detector.DetectUnsupported(context.Background())

			if c.stripped {
				assert.True(t, mapset.NewThreadUnsafeSet[string]("eth_callMany").Equal(unsupported))
			} else {
				require.NotNil(t, unsupported)
				assert.True(t, unsupported.IsEmpty())
			}
		})
	}
}

// An error neither pattern list knows says nothing about the method, even when the node
// answered the other probes in the same round: detection stays lenient and never strips a
// method because of a blip.
func TestMethodProbeDetectorKeepsMethodOnUnrecognisedError(t *testing.T) {
	connector := mocks.NewConnectorMock()
	connector.
		On("SendRequest", mock.Anything, mock.MatchedBy(requestFor("eth_callMany"))).
		Return(protocol.NewReplyError("1", protocol.ResponseErrorWithData(-32000, "header not found", nil), protocol.JsonRpc, protocol.TotalFailure)).
		Once()
	connector.
		On("SendRequest", mock.Anything, mock.MatchedBy(requestFor("debug_storageRangeAt"))).
		Return(protocol.NewSimpleHttpUpstreamResponse("1", []byte(`{}`), protocol.JsonRpc)).
		Once()

	detector := evm_methods.NewMethodProbeDetector(
		"upstream-1", chains.ETHEREUM, connector, time.Second,
		mapset.NewThreadUnsafeSet[string]("eth_callMany", "debug_storageRangeAt"),
	)

	unsupported := detector.DetectUnsupported(context.Background())

	require.NotNil(t, unsupported)
	assert.True(t, unsupported.IsEmpty(), "an unrecognised error must not strip the method; got %v", unsupported.ToSlice())
}

// A method proven in one round survives an unrecognised error in the next: the merge
// skips inconclusive answers, so a single blip cannot overwrite what is known.
func TestMethodProbeDetectorKeepsProvenMethodThroughUnrecognisedError(t *testing.T) {
	connector := mocks.NewConnectorMock()
	connector.
		On("SendRequest", mock.Anything, mock.MatchedBy(requestFor("eth_callMany"))).
		Return(protocol.NewSimpleHttpUpstreamResponse("1", []byte(`[]`), protocol.JsonRpc)).
		Once()
	connector.
		On("SendRequest", mock.Anything, mock.MatchedBy(requestFor("eth_callMany"))).
		Return(protocol.NewReplyError("1", protocol.ResponseErrorWithData(-32603, "Internal error", nil), protocol.JsonRpc, protocol.TotalFailure)).
		Once()

	detector := evm_methods.NewMethodProbeDetector(
		"upstream-1", chains.ETHEREUM, connector, time.Second,
		mapset.NewThreadUnsafeSet[string]("eth_callMany"),
	)

	first := detector.DetectUnsupported(context.Background())
	require.NotNil(t, first)
	require.True(t, first.IsEmpty(), "got %v", first.ToSlice())

	second := detector.DetectUnsupported(context.Background())
	require.NotNil(t, second)
	assert.True(t, second.IsEmpty(), "a proven method must survive a transient error; got %v", second.ToSlice())
}

// An error nodecore made itself - a timeout, a transport failure - says nothing about the
// method, even when the node answered the other probes in the same round.
func TestMethodProbeDetectorKeepsMethodOnTransportFailure(t *testing.T) {
	connector := mocks.NewConnectorMock()
	connector.
		On("SendRequest", mock.Anything, mock.MatchedBy(requestFor("eth_callMany"))).
		Return(protocol.NewReplyError("1", protocol.CtxError(context.DeadlineExceeded), protocol.JsonRpc, protocol.TotalFailure)).
		Once()
	connector.
		On("SendRequest", mock.Anything, mock.MatchedBy(requestFor("debug_storageRangeAt"))).
		Return(protocol.NewSimpleHttpUpstreamResponse("1", []byte(`{}`), protocol.JsonRpc)).
		Once()

	detector := evm_methods.NewMethodProbeDetector(
		"upstream-1", chains.ETHEREUM, connector, time.Second,
		mapset.NewThreadUnsafeSet[string]("eth_callMany", "debug_storageRangeAt"),
	)

	unsupported := detector.DetectUnsupported(context.Background())

	require.NotNil(t, unsupported)
	assert.True(t, unsupported.IsEmpty(), "a transport failure must not strip the method; got %v", unsupported.ToSlice())
}

// Once a later round proves the method exists, a stripped method is announced again.
func TestMethodProbeDetectorReannouncesMethodOnceProven(t *testing.T) {
	connector := mocks.NewConnectorMock()
	connector.
		On("SendRequest", mock.Anything, mock.MatchedBy(requestFor("eth_callMany"))).
		Return(protocol.NewReplyError("1", protocol.ResponseErrorWithMessage("method error; invalid method: eth_callMany"), protocol.JsonRpc, protocol.TotalFailure)).
		Once()
	connector.
		On("SendRequest", mock.Anything, mock.MatchedBy(requestFor("eth_callMany"))).
		Return(protocol.NewReplyError("1", protocol.ResponseErrorWithData(protocol.InvalidParams, "Invalid params", "No more params"), protocol.JsonRpc, protocol.TotalFailure)).
		Once()
	connector.
		On("SendRequest", mock.Anything, mock.MatchedBy(requestFor("debug_storageRangeAt"))).
		Return(protocol.NewSimpleHttpUpstreamResponse("1", []byte(`{}`), protocol.JsonRpc)).
		Twice()

	detector := evm_methods.NewMethodProbeDetector(
		"upstream-1", chains.ETHEREUM, connector, time.Second,
		mapset.NewThreadUnsafeSet[string]("eth_callMany", "debug_storageRangeAt"),
	)

	first := detector.DetectUnsupported(context.Background())
	require.True(t, mapset.NewThreadUnsafeSet[string]("eth_callMany").Equal(first), "got %v", first.ToSlice())

	second := detector.DetectUnsupported(context.Background())
	require.NotNil(t, second)
	assert.True(t, second.IsEmpty(), "a params complaint is proof the method exists; got %v", second.ToSlice())
}

// After a reset the detector knows nothing about the node: a probe without an answer no
// longer falls back to what an earlier node answered.
func TestMethodProbeDetectorResetForgetsTheRetainedAnswers(t *testing.T) {
	connector := mocks.NewConnectorMock()
	connector.
		On("SendRequest", mock.Anything, mock.MatchedBy(requestFor("trace_callMany"))).
		Return(protocol.NewReplyError("1", protocol.ResponseErrorWithMessage("Method not found"), protocol.JsonRpc, protocol.TotalFailure)).
		Once()
	connector.
		On("SendRequest", mock.Anything, mock.MatchedBy(requestFor("trace_callMany"))).
		Return(protocol.NewReplyError("1", protocol.ResponseErrorWithMessage("connection reset by peer"), protocol.JsonRpc, protocol.TotalFailure)).
		Once()

	detector := evm_methods.NewMethodProbeDetector(
		"upstream-1", chains.ETHEREUM, connector, time.Second,
		mapset.NewThreadUnsafeSet[string]("trace_callMany"),
	)
	require.False(t, detector.DetectUnsupported(context.Background()).IsEmpty())

	detector.Reset()

	assert.Nil(t, detector.DetectUnsupported(context.Background()),
		"nothing is known about the node after a reset, so an unanswered probe gives no verdict")
}

// A round whose context was cancelled is no verdict: Stop does not wait for it, so it can
// end after a Reset, and what it learned belongs to the node from before the reset.
func TestMethodProbeDetectorCancelledRoundLearnsNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	connector := mocks.NewConnectorMock()
	connector.
		On("SendRequest", mock.Anything, mock.MatchedBy(requestFor("trace_callMany"))).
		Run(func(_ mock.Arguments) { cancel() }).
		Return(protocol.NewReplyError("1", protocol.ResponseErrorWithMessage("Method not found"), protocol.JsonRpc, protocol.TotalFailure)).
		Once()
	connector.
		On("SendRequest", mock.Anything, mock.MatchedBy(requestFor("trace_callMany"))).
		Return(protocol.NewReplyError("1", protocol.ResponseErrorWithMessage("connection reset by peer"), protocol.JsonRpc, protocol.TotalFailure)).
		Once()

	detector := evm_methods.NewMethodProbeDetector(
		"upstream-1", chains.ETHEREUM, connector, time.Second,
		mapset.NewThreadUnsafeSet[string]("trace_callMany"),
	)

	assert.Nil(t, detector.DetectUnsupported(ctx), "a cancelled round has no verdict")
	assert.Nil(t, detector.DetectUnsupported(context.Background()), "and it left nothing behind")
}
