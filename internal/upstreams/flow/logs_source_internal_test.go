package flow

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/bytedance/sonic"
	mapset "github.com/deckarep/golang-set/v2"
	"github.com/drpcorg/nodecore/internal/config"
	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/rating"
	"github.com/drpcorg/nodecore/internal/upstreams"
	"github.com/drpcorg/nodecore/internal/upstreams/connectors"
	"github.com/drpcorg/nodecore/pkg/blockchain"
	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/nodecore/pkg/test_utils"
	"github.com/drpcorg/nodecore/pkg/test_utils/mocks"
	"github.com/drpcorg/nodecore/pkg/test_utils/specs_utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func logsTestUpConfig() *config.Upstream {
	return &config.Upstream{
		Id:           "id",
		PollInterval: 10 * time.Millisecond,
		Options:      &chains.Options{InternalTimeout: 5 * time.Second},
	}
}

// logsTestUpstream is test_utils.TestEvmUpstream with its own id, as in
// production, where the response's upstream id is the one the strategy selected.
func logsTestUpstream(id string, connector connectors.ApiConnector) *upstreams.GenericUpstream {
	cfg := logsTestUpConfig()
	cfg.Id = id
	return upstreams.NewGenericUpstreamWithParams(upstreams.GenericUpstreamParams{
		Id:         id,
		Chain:      chains.ETHEREUM,
		Connectors: []connectors.ApiConnector{connector},
		Config:     cfg,
		Index:      "00012",
		State:      protocol.DefaultUpstreamState(logsMethodsMock(), mapset.NewThreadUnsafeSet[protocol.Cap](), "00012", nil, nil),
	})
}

func logsMethodsMock() *mocks.MethodsMock {
	m := mocks.NewMethodsMock()
	m.On("GetSupportedMethods").Return(mapset.NewThreadUnsafeSet[string]("eth_getLogs", "eth_getBlockByHash"))
	m.On("HasMethod", "eth_getLogs").Return(true)
	m.On("HasMethod", "eth_getBlockByHash").Return(true)
	m.On("HasMethod", mock.Anything).Return(false).Maybe()
	return m
}

// byMethod matches a SendRequest call by its JSON-RPC method.
func byMethod(method string) any {
	return mock.MatchedBy(func(r protocol.RequestHolder) bool { return r.Method() == method })
}

// byMethodAndParam matches a SendRequest call by method and a substring of its body.
func byMethodAndParam(method, param string) any {
	return mock.MatchedBy(func(r protocol.RequestHolder) bool {
		body, err := r.Body()
		return r.Method() == method && err == nil && bytes.Contains(body, []byte(param))
	})
}

// readWithin reads the next source event, failing after timeout.
func readWithin(t *testing.T, ch <-chan protocol.SubResponse, timeout time.Duration) protocol.SubResponse {
	t.Helper()
	select {
	case r, ok := <-ch:
		require.True(t, ok, "source channel closed unexpectedly")
		return r
	case <-time.After(timeout):
		t.Fatal("timed out waiting for a source event")
		return nil
	}
}

// publishLogsUpstream registers an Available upstream at the given head height
// whose advertised methods include eth_getLogs.
func publishLogsUpstream(chSup interface {
	PublishUpstreamEvent(protocol.UpstreamEvent)
}, id string, height uint64) {
	chSup.PublishUpstreamEvent(test_utils.CreateEvent(
		id,
		protocol.Available,
		protocol.Block{Height: height, Hash: blockchain.NewHashIdFromString("00")},
		logsMethodsMock(),
	))
	time.Sleep(10 * time.Millisecond)
}

func newLogsTestRegistry(upSup *mocks.UpstreamSupervisorMock) *rating.RatingRegistry {
	return rating.NewRatingRegistry(upSup, nil, &config.ScorePolicyConfig{
		CalculationFunctionName: config.DefaultLatencyPolicyFuncName,
		CalculationInterval:     time.Minute,
	})
}

// fetchBlockLogs must pick an upstream whose head is at >= the block height (not
// the head producer): a too-low upstream is never queried.
func TestFetchBlockLogsSelectsByHeightAndParses(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	chSup := test_utils.CreateChainSupervisor() // ARBITRUM
	publishLogsUpstream(chSup, "high", 100)
	publishLogsUpstream(chSup, "low", 50)

	connHigh := mocks.NewConnectorMock()
	connLow := mocks.NewConnectorMock()
	upHigh := test_utils.TestEvmUpstream(connHigh, logsTestUpConfig(), logsMethodsMock(), nil)
	upLow := test_utils.TestEvmUpstream(connLow, logsTestUpConfig(), logsMethodsMock(), nil)

	upSup := mocks.NewUpstreamSupervisorMock()
	upSup.On("GetChainSupervisor", chains.ARBITRUM).Return(chSup)
	upSup.On("GetUpstream", "high").Return(upHigh).Maybe()
	upSup.On("GetUpstream", "low").Return(upLow).Maybe()

	logsJSON := []byte(`[{"address":"0xabc","topics":["0x1"],"removed":false}]`)
	connHigh.On("SendRequest", mock.Anything, mock.Anything).Return(protocol.NewSimpleHttpUpstreamResponse("1", logsJSON, protocol.JsonRpc))

	block := protocol.Block{Height: 100, Hash: blockchain.NewHashIdFromString("aa")}
	logs, upstreamId := fetchBlockLogs(context.Background(), upSup, chains.ARBITRUM, chSup, newLogsTestRegistry(upSup), nil, block, time.Time{})

	require.Len(t, logs, 1)
	assert.Equal(t, "id", upstreamId) // GenericUpstream id from TestEvmUpstream
	connLow.AssertNotCalled(t, "SendRequest", mock.Anything, mock.Anything)
}

// A block with no upstream at its height is skipped (nil), not a terminal error.
func TestFetchBlockLogsNoUpstreamAtHeight(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	chSup := test_utils.CreateChainSupervisor()
	publishLogsUpstream(chSup, "low", 50)

	conn := mocks.NewConnectorMock()
	up := test_utils.TestEvmUpstream(conn, logsTestUpConfig(), logsMethodsMock(), nil)
	upSup := mocks.NewUpstreamSupervisorMock()
	upSup.On("GetChainSupervisor", chains.ARBITRUM).Return(chSup)
	upSup.On("GetUpstream", "low").Return(up).Maybe()

	block := protocol.Block{Height: 100, Hash: blockchain.NewHashIdFromString("aa")}
	logs, upstreamId := fetchBlockLogs(context.Background(), upSup, chains.ARBITRUM, chSup, newLogsTestRegistry(upSup), nil, block, time.Time{})

	assert.Nil(t, logs)
	assert.Empty(t, upstreamId)
	conn.AssertNotCalled(t, "SendRequest", mock.Anything, mock.Anything)
}

// An upstream that errors on eth_getLogs causes the block to be skipped (nil)
// after the bounded walk-down, not a terminal failure.
func TestFetchBlockLogsErrorSkipsBlock(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	chSup := test_utils.CreateChainSupervisor()
	publishLogsUpstream(chSup, "high", 100)

	conn := mocks.NewConnectorMock()
	up := test_utils.TestEvmUpstream(conn, logsTestUpConfig(), logsMethodsMock(), nil)
	upSup := mocks.NewUpstreamSupervisorMock()
	upSup.On("GetChainSupervisor", chains.ARBITRUM).Return(chSup)
	upSup.On("GetUpstream", "high").Return(up).Maybe()

	conn.On("SendRequest", mock.Anything, mock.Anything).
		Return(protocol.NewTotalFailureFromErr("1", assert.AnError, protocol.JsonRpc))

	block := protocol.Block{Height: 100, Hash: blockchain.NewHashIdFromString("aa")}
	logs, _ := fetchBlockLogs(context.Background(), upSup, chains.ARBITRUM, chSup, newLogsTestRegistry(upSup), nil, block, time.Time{})

	assert.Nil(t, logs)
}

func TestBlockNotReady(t *testing.T) {
	notReady := []string{
		"block range extends beyond current head block",
		"requested block range [100, 100] is beyond latest executed block 99 (node is still syncing)",
		"block not found: 0xaa",
		"failed to fetch header by hash 0xaa: block not found for hash 0xaa",
		"unknown block",
		"header not found",
		"failed to fetch block result from Tendermint 100: could not find results for height #100",
	}
	for _, msg := range notReady {
		assert.True(t, blockNotReady(&protocol.ResponseError{Message: msg}), msg)
	}
	for _, msg := range []string{"execution reverted", "query returned more than 10000 results", ""} {
		assert.False(t, blockNotReady(&protocol.ResponseError{Message: msg}), msg)
	}
	assert.False(t, blockNotReady(nil))
}

// erigon-like: the upstream announced the block but answers "not ready" for a
// moment; the block is asked again and its logs are served.
func TestFetchBlockLogsRetriesNotReadyBlock(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	chSup := test_utils.CreateChainSupervisor()
	publishLogsUpstream(chSup, "high", 100)

	conn := mocks.NewConnectorMock()
	up := test_utils.TestEvmUpstream(conn, logsTestUpConfig(), logsMethodsMock(), nil)
	upSup := mocks.NewUpstreamSupervisorMock()
	upSup.On("GetChainSupervisor", chains.ARBITRUM).Return(chSup)
	upSup.On("GetUpstream", "high").Return(up).Maybe()

	notReady := protocol.NewTotalFailureFromErr("1", protocol.ResponseErrorWithMessage("block range extends beyond current head block"), protocol.JsonRpc)
	conn.On("SendRequest", mock.Anything, mock.Anything).Return(notReady).Twice()
	conn.On("SendRequest", mock.Anything, mock.Anything).
		Return(protocol.NewSimpleHttpUpstreamResponse("1", []byte(`[{"address":"0xa","topics":["0x1"]}]`), protocol.JsonRpc))

	block := protocol.Block{Height: 100, Hash: blockchain.NewHashIdFromString("aa")}
	logs, _ := fetchBlockLogs(context.Background(), upSup, chains.ARBITRUM, chSup, newLogsTestRegistry(upSup), nil, block, time.Now().Add(2*time.Second))

	require.Len(t, logs, 1)
	conn.AssertNumberOfCalls(t, "SendRequest", 3)
}

// A block that stays "not ready" is asked again only until the deadline.
func TestFetchBlockLogsNotReadyUntilDeadline(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	chSup := test_utils.CreateChainSupervisor()
	publishLogsUpstream(chSup, "high", 100)

	conn := mocks.NewConnectorMock()
	up := test_utils.TestEvmUpstream(conn, logsTestUpConfig(), logsMethodsMock(), nil)
	upSup := mocks.NewUpstreamSupervisorMock()
	upSup.On("GetChainSupervisor", chains.ARBITRUM).Return(chSup)
	upSup.On("GetUpstream", "high").Return(up).Maybe()
	conn.On("SendRequest", mock.Anything, mock.Anything).
		Return(protocol.NewTotalFailureFromErr("1", protocol.ResponseErrorWithMessage("block not found: 0xaa"), protocol.JsonRpc))

	block := protocol.Block{Height: 100, Hash: blockchain.NewHashIdFromString("aa")}
	start := time.Now()
	logs, _ := fetchBlockLogs(context.Background(), upSup, chains.ARBITRUM, chSup, newLogsTestRegistry(upSup), nil, block, time.Now().Add(400*time.Millisecond))

	assert.Nil(t, logs)
	assert.GreaterOrEqual(t, time.Since(start), 400*time.Millisecond)
	assert.Less(t, time.Since(start), 2*time.Second)
}

// An upstream that cannot serve the block yet does not delay another upstream
// that can: it is asked right away, as for any other error.
func TestFetchBlockLogsNotReadyFallsThroughToNextUpstream(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	for i := 0; i < 10; i++ { // the order of unrated upstreams is shuffled
		chSup := test_utils.CreateChainSupervisor()
		publishLogsUpstream(chSup, "erigon", 100)
		publishLogsUpstream(chSup, "geth", 100)

		connErigon := mocks.NewConnectorMock()
		connGeth := mocks.NewConnectorMock()
		upSup := mocks.NewUpstreamSupervisorMock()
		upSup.On("GetChainSupervisor", chains.ARBITRUM).Return(chSup)
		upSup.On("GetUpstream", "erigon").Return(test_utils.TestEvmUpstream(connErigon, logsTestUpConfig(), logsMethodsMock(), nil)).Maybe()
		upSup.On("GetUpstream", "geth").Return(test_utils.TestEvmUpstream(connGeth, logsTestUpConfig(), logsMethodsMock(), nil)).Maybe()
		connErigon.On("SendRequest", mock.Anything, mock.Anything).
			Return(protocol.NewTotalFailureFromErr("1", protocol.ResponseErrorWithMessage("block range extends beyond current head block"), protocol.JsonRpc)).Maybe()
		connGeth.On("SendRequest", mock.Anything, mock.Anything).
			Return(protocol.NewSimpleHttpUpstreamResponse("1", []byte(`[{"address":"0xa","topics":["0x1"]}]`), protocol.JsonRpc))

		block := protocol.Block{Height: 100, Hash: blockchain.NewHashIdFromString("aa")}
		start := time.Now()
		logs, _ := fetchBlockLogs(context.Background(), upSup, chains.ARBITRUM, chSup, newLogsTestRegistry(upSup), nil, block, time.Now().Add(3*time.Second))

		require.Len(t, logs, 1)
		assert.Less(t, time.Since(start), logsNotReadyStep/2)
		connGeth.AssertNumberOfCalls(t, "SendRequest", 1)
	}
}

// An upstream that fails with another error at the same height is asked once:
// it neither uses up the attempts while the other upstream is not ready nor
// is asked again every round.
func TestFetchBlockLogsNotReadyWithFailingUpstream(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	chSup := test_utils.CreateChainSupervisor()
	publishLogsUpstream(chSup, "erigon", 100)
	publishLogsUpstream(chSup, "broken", 100)

	connErigon := mocks.NewConnectorMock()
	connBroken := mocks.NewConnectorMock()
	upSup := mocks.NewUpstreamSupervisorMock()
	upSup.On("GetChainSupervisor", chains.ARBITRUM).Return(chSup)
	upSup.On("GetUpstream", "erigon").Return(logsTestUpstream("erigon", connErigon)).Maybe()
	upSup.On("GetUpstream", "broken").Return(logsTestUpstream("broken", connBroken)).Maybe()
	connErigon.On("SendRequest", mock.Anything, mock.Anything).
		Return(protocol.NewTotalFailureFromErr("1", protocol.ResponseErrorWithMessage("block range extends beyond current head block"), protocol.JsonRpc)).Times(3)
	connErigon.On("SendRequest", mock.Anything, mock.Anything).
		Return(protocol.NewSimpleHttpUpstreamResponse("1", []byte(`[{"address":"0xa","topics":["0x1"]}]`), protocol.JsonRpc))
	connBroken.On("SendRequest", mock.Anything, mock.Anything).
		Return(protocol.NewTotalFailureFromErr("1", assert.AnError, protocol.JsonRpc))

	block := protocol.Block{Height: 100, Hash: blockchain.NewHashIdFromString("aa")}
	logs, upstreamId := fetchBlockLogs(context.Background(), upSup, chains.ARBITRUM, chSup, newLogsTestRegistry(upSup), nil, block, time.Now().Add(2*time.Second))

	require.Len(t, logs, 1)
	assert.Equal(t, "erigon", upstreamId)
	connErigon.AssertNumberOfCalls(t, "SendRequest", 4)
	connBroken.AssertNumberOfCalls(t, "SendRequest", 1)
}

// Other upstream errors are not waited on.
func TestFetchBlockLogsOtherErrorNotDelayed(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	chSup := test_utils.CreateChainSupervisor()
	publishLogsUpstream(chSup, "high", 100)

	conn := mocks.NewConnectorMock()
	up := test_utils.TestEvmUpstream(conn, logsTestUpConfig(), logsMethodsMock(), nil)
	upSup := mocks.NewUpstreamSupervisorMock()
	upSup.On("GetChainSupervisor", chains.ARBITRUM).Return(chSup)
	upSup.On("GetUpstream", "high").Return(up).Maybe()
	conn.On("SendRequest", mock.Anything, mock.Anything).
		Return(protocol.NewTotalFailureFromErr("1", assert.AnError, protocol.JsonRpc))

	block := protocol.Block{Height: 100, Hash: blockchain.NewHashIdFromString("aa")}
	start := time.Now()
	logs, _ := fetchBlockLogs(context.Background(), upSup, chains.ARBITRUM, chSup, newLogsTestRegistry(upSup), nil, block, time.Now().Add(3*time.Second))

	assert.Nil(t, logs)
	assert.Less(t, time.Since(start), 500*time.Millisecond)
}

// archiveOnly is the matcher of a group-label selector admitting only the
// "admitted" upstream, as an API key restricted to "archive" adds.
func archiveOnly() []Matcher {
	return []Matcher{NewGroupLabelMatcher([]string{"archive"}, func(upstreamId string) mapset.Set[string] {
		if upstreamId == "admitted" {
			return mapset.NewThreadUnsafeSet("archive")
		}
		return mapset.NewThreadUnsafeSet[string]()
	})}
}

// The client's selectors restrict which upstreams serve a block's logs, not
// only which ones announce it: one outside them is never asked, even at the
// height.
func TestFetchBlockLogsHonorsSelectors(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	chSup := test_utils.CreateChainSupervisor()
	publishLogsUpstream(chSup, "admitted", 100)
	publishLogsUpstream(chSup, "outside", 100)

	connAdmitted := mocks.NewConnectorMock()
	connOutside := mocks.NewConnectorMock()
	upSup := mocks.NewUpstreamSupervisorMock()
	upSup.On("GetChainSupervisor", chains.ARBITRUM).Return(chSup)
	upSup.On("GetUpstream", "admitted").Return(logsTestUpstream("admitted", connAdmitted)).Maybe()
	upSup.On("GetUpstream", "outside").Return(logsTestUpstream("outside", connOutside)).Maybe()
	connAdmitted.On("SendRequest", mock.Anything, mock.Anything).
		Return(protocol.NewTotalFailureFromErr("1", assert.AnError, protocol.JsonRpc)).Once()
	connAdmitted.On("SendRequest", mock.Anything, mock.Anything).
		Return(protocol.NewSimpleHttpUpstreamResponse("1", []byte(`[{"address":"0xa","topics":["0x1"]}]`), protocol.JsonRpc))
	connOutside.On("SendRequest", mock.Anything, mock.Anything).
		Return(protocol.NewSimpleHttpUpstreamResponse("1", []byte(`[]`), protocol.JsonRpc)).Maybe()

	block := protocol.Block{Height: 100, Hash: blockchain.NewHashIdFromString("aa")}
	logs, upstreamId := fetchBlockLogs(context.Background(), upSup, chains.ARBITRUM, chSup, newLogsTestRegistry(upSup), archiveOnly(), block, time.Time{})

	// the admitted upstream's first error does not hand the block to the other one
	assert.Nil(t, logs)
	assert.Empty(t, upstreamId)
	connOutside.AssertNotCalled(t, "SendRequest", mock.Anything, mock.Anything)

	logs, upstreamId = fetchBlockLogs(context.Background(), upSup, chains.ARBITRUM, chSup, newLogsTestRegistry(upSup), archiveOnly(), block, time.Time{})
	require.Len(t, logs, 1)
	assert.Equal(t, "admitted", upstreamId)
	connOutside.AssertNotCalled(t, "SendRequest", mock.Anything, mock.Anything)
}

// Ancestors are resolved only on upstreams matching the client's selectors.
func TestBlockByHashResolverHonorsSelectors(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	chSup := test_utils.CreateChainSupervisor()
	publishLogsUpstream(chSup, "outside", 100)

	conn := mocks.NewConnectorMock()
	upSup := mocks.NewUpstreamSupervisorMock()
	upSup.On("GetChainSupervisor", chains.ARBITRUM).Return(chSup)
	upSup.On("GetUpstream", "outside").Return(logsTestUpstream("outside", conn)).Maybe()

	resolve := blockByHashResolver(upSup, chains.ARBITRUM, chSup, newLogsTestRegistry(upSup), archiveOnly())
	_, err := resolve(context.Background(), blockchain.NewHashIdFromString("aa"), 100)

	require.Error(t, err)
	conn.AssertNotCalled(t, "SendRequest", mock.Anything, mock.Anything)
}

// requireSourceRequestDeadline checks the context a source handed to a connector: the source
// runs on the engine's context, which is only ever cancelled, so each of its requests needs a
// deadline of its own (logsRequestTimeout, pendingTxRequestTimeout).
func requireSourceRequestDeadline(t *testing.T, ctx context.Context) {
	t.Helper()
	require.NotNil(t, ctx, "the connector was not called")
	deadline, ok := ctx.Deadline()
	require.True(t, ok, "the request reached the connector without a deadline")
	remaining := time.Until(deadline)
	assert.LessOrEqual(t, remaining, 60*time.Second)
	assert.Greater(t, remaining, 50*time.Second)
}

// A node that stalls in the middle of its answer must not hold the logs source for good: the
// eth_getLogs fetch carries its own deadline even though its caller's context has none.
func TestFetchBlockLogsBoundsItsRequest(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	chSup := test_utils.CreateChainSupervisor()
	publishLogsUpstream(chSup, "high", 100)
	conn := mocks.NewConnectorMock()
	upSup := mocks.NewUpstreamSupervisorMock()
	upSup.On("GetChainSupervisor", chains.ARBITRUM).Return(chSup)
	upSup.On("GetUpstream", "high").Return(logsTestUpstream("high", conn)).Maybe()

	var sent context.Context
	conn.On("SendRequest", mock.Anything, mock.Anything).
		Run(func(args mock.Arguments) { sent = args.Get(0).(context.Context) }).
		Return(protocol.NewSimpleHttpUpstreamResponse("1", []byte(`[]`), protocol.JsonRpc))

	block := protocol.Block{Height: 100, Hash: blockchain.NewHashIdFromString("aa")}
	fetchBlockLogs(context.Background(), upSup, chains.ARBITRUM, chSup, newLogsTestRegistry(upSup), nil, block, time.Time{})

	requireSourceRequestDeadline(t, sent)
}

// The same for the eth_getBlockByHash that fills the gaps of the block stream.
func TestBlockByHashResolverBoundsItsRequest(t *testing.T) {
	specs_utils.LoadMethodSpecs()

	chSup := test_utils.CreateChainSupervisor()
	publishLogsUpstream(chSup, "high", 100)
	conn := mocks.NewConnectorMock()
	upSup := mocks.NewUpstreamSupervisorMock()
	upSup.On("GetChainSupervisor", chains.ARBITRUM).Return(chSup)
	upSup.On("GetUpstream", "high").Return(logsTestUpstream("high", conn)).Maybe()

	var sent context.Context
	conn.On("SendRequest", mock.Anything, mock.Anything).
		Run(func(args mock.Arguments) { sent = args.Get(0).(context.Context) }).
		Return(protocol.NewSimpleHttpUpstreamResponse("1", []byte(`null`), protocol.JsonRpc))

	resolve := blockByHashResolver(upSup, chains.ARBITRUM, chSup, newLogsTestRegistry(upSup), nil)
	_, err := resolve(context.Background(), blockchain.NewHashIdFromString("aa"), 100)

	require.Error(t, err, "the only upstream does not know the block")
	requireSourceRequestDeadline(t, sent)
}

func TestSetRemovedTrue(t *testing.T) {
	out := setRemovedTrue([]byte(`{"address":"0xabc","removed":false,"topics":["0x1"]}`))
	var parsed map[string]any
	require.NoError(t, sonic.Unmarshal(out, &parsed))
	assert.Equal(t, true, parsed["removed"])
	assert.Equal(t, "0xabc", parsed["address"])
	assert.Len(t, parsed["topics"], 1)

	// adds the field when absent
	out = setRemovedTrue([]byte(`{"address":"0xabc"}`))
	require.NoError(t, sonic.Unmarshal(out, &parsed))
	assert.Equal(t, true, parsed["removed"])

	// invalid json is returned unchanged
	bad := []byte(`not json`)
	assert.Equal(t, bad, setRemovedTrue(bad))
}

// --- newLogsSourceBuilder (end-to-end source goroutine) ------------------

// logsTestFilter is the filter the production code builds for a selector-less
// logs request: available upstreams advertising LogsCap.
var logsTestFilter = matcherFilter(NewMultiMatcher(NewStatusMatcher(), NewCapMatcher(protocol.LogsCap, "logs")))

func logsCaps() mapset.Set[protocol.Cap] {
	return mapset.NewThreadUnsafeSet[protocol.Cap](protocol.WsCap, protocol.NewHeadsCap, protocol.LogsCap)
}

// registerLogsUpstream publishes a StateUpstreamEvent so the chain supervisor
// knows the upstream's caps + methods + availability. State events set caps but
// do NOT drive the head stream - heads are advanced via publishHead.
func registerLogsUpstream(chSup upstreams.ChainSupervisor, id string, caps mapset.Set[protocol.Cap]) {
	state := protocol.DefaultUpstreamState(logsMethodsMock(), caps, "idx", nil, nil)
	state.Status = protocol.Available
	chSup.PublishUpstreamEvent(protocol.UpstreamEvent{
		Id:        id,
		EventType: &protocol.StateUpstreamEvent{State: &state},
	})
	time.Sleep(30 * time.Millisecond)
}

// publishHead advances an upstream's head via a HeadUpstreamEvent, which is what
// triggers a HeadWrapper on the state stream (and refreshes the per-upstream head
// snapshot read by the height matcher).
func publishHead(chSup upstreams.ChainSupervisor, id string, height uint64, hash, parent string) {
	chSup.PublishUpstreamEvent(protocol.UpstreamEvent{
		Id: id,
		EventType: &protocol.HeadUpstreamEvent{
			Status: protocol.Available,
			Head: protocol.Block{
				Height:     height,
				Hash:       blockchain.NewHashIdFromString(hash),
				ParentHash: blockchain.NewHashIdFromString(parent),
			},
		},
	})
	time.Sleep(30 * time.Millisecond)
}

func readWsResponse(t *testing.T, ch <-chan protocol.SubResponse) protocol.SubResponse {
	t.Helper()
	select {
	case r, ok := <-ch:
		require.True(t, ok, "source channel closed unexpectedly")
		return r
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for a source event")
		return nil
	}
}

func assertRemoved(t *testing.T, r protocol.SubResponse, want bool) {
	t.Helper()
	require.NotNil(t, r)
	require.Nil(t, r.GetError(), "unexpected terminal frame")
	var m map[string]any
	require.NoError(t, sonic.Unmarshal(r.GetMessage(), &m))
	removed, _ := m["removed"].(bool)
	assert.Equal(t, want, removed)
}

func logsSourceTestSetup(t *testing.T, sendResult protocol.ResponseHolder) (upstreams.ChainSupervisor, *mocks.UpstreamSupervisorMock, *rating.RatingRegistry) {
	t.Helper()
	specs_utils.LoadMethodSpecs()
	chSup := test_utils.CreateChainSupervisor() // ARBITRUM
	conn := mocks.NewConnectorMock()
	if sendResult != nil {
		conn.On("SendRequest", mock.Anything, mock.Anything).Return(sendResult)
	}
	up := test_utils.TestEvmUpstream(conn, logsTestUpConfig(), logsMethodsMock(), nil)
	upSup := mocks.NewUpstreamSupervisorMock()
	upSup.On("GetChainSupervisor", chains.ARBITRUM).Return(chSup)
	upSup.On("GetUpstream", mock.Anything).Return(up).Maybe()
	return chSup, upSup, newLogsTestRegistry(upSup)
}

// A new canonical block makes the source fetch its logs and fan each one out as a
// separate event with removed:false. Source.Buffer is the enlarged logs buffer.
func TestLogsSourceEmitsPerLog(t *testing.T) {
	twoLogs := protocol.NewSimpleHttpUpstreamResponse("1",
		[]byte(`[{"address":"0xa","topics":["0x1"],"removed":false},{"address":"0xb","topics":["0x2"],"removed":false}]`),
		protocol.JsonRpc)
	chSup, upSup, registry := logsSourceTestSetup(t, twoLogs)
	registerLogsUpstream(chSup, "up1", logsCaps()) // caps before build

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src, err := newLogsSourceBuilder(upSup, chains.ARBITRUM, registry, logsTestFilter, nil)(ctx)
	require.NoError(t, err)
	assert.Equal(t, logsBufferSize, src.Buffer)

	time.Sleep(50 * time.Millisecond) // let StreamBlockUpdates subscribe
	publishHead(chSup, "up1", 100, "a0", "99")

	assertRemoved(t, readWsResponse(t, src.Events), false)
	assertRemoved(t, readWsResponse(t, src.Events), false)
}

// A reorg drops the orphaned block's cached logs with removed:true, then emits
// the new chain's logs with removed:false - including the reorged-in parent,
// fetched by hash since it never was a head.
func TestLogsSourceReorgReemitsRemoved(t *testing.T) {
	specs_utils.LoadMethodSpecs()
	chSup := test_utils.CreateChainSupervisor()
	conn := mocks.NewConnectorMock()
	conn.On("SendRequest", mock.Anything, byMethod("eth_getBlockByHash")).
		Return(protocol.NewSimpleHttpUpstreamResponse("1", []byte(`{"hash":"0xde","parentHash":"0x99","number":"0x64"}`), protocol.JsonRpc))
	conn.On("SendRequest", mock.Anything, byMethod("eth_getLogs")).
		Return(protocol.NewSimpleHttpUpstreamResponse("1", []byte(`[{"address":"0xa","topics":["0x1"],"removed":false}]`), protocol.JsonRpc))
	up := test_utils.TestEvmUpstream(conn, logsTestUpConfig(), logsMethodsMock(), nil)
	upSup := mocks.NewUpstreamSupervisorMock()
	upSup.On("GetChainSupervisor", chains.ARBITRUM).Return(chSup)
	upSup.On("GetUpstream", mock.Anything).Return(up).Maybe()
	registry := newLogsTestRegistry(upSup)
	registerLogsUpstream(chSup, "up1", logsCaps())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src, err := newLogsSourceBuilder(upSup, chains.ARBITRUM, registry, logsTestFilter, nil)(ctx)
	require.NoError(t, err)

	time.Sleep(50 * time.Millisecond)
	publishHead(chSup, "up1", 100, "a0", "99")
	assertRemoved(t, readWsResponse(t, src.Events), false) // block 100 logs

	// Height 101 builds on a different 100 ("de") -> reorg: drop a0, new de, new 101.
	publishHead(chSup, "up1", 101, "a1", "de")
	assertRemoved(t, readWsResponse(t, src.Events), true)  // a0 re-emitted as removed
	assertRemoved(t, readWsResponse(t, src.Events), false) // de logs
	assertRemoved(t, readWsResponse(t, src.Events), false) // block 101 logs
}

// With no LogsCap on the chain, the source emits a terminal frame immediately so
// clients fall back to the generic node-backed path.
func TestLogsSourceTerminatesWhenLogsCapAbsentAtStart(t *testing.T) {
	chSup, upSup, registry := logsSourceTestSetup(t, nil)
	_ = chSup // no upstream published -> no LogsCap

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src, err := newLogsSourceBuilder(upSup, chains.ARBITRUM, registry, logsTestFilter, nil)(ctx)
	require.NoError(t, err)

	r := readWsResponse(t, src.Events)
	require.NotNil(t, r.GetError(), "expected a terminal error frame when LogsCap is absent")
}

// Losing LogsCap mid-stream terminates the source on the next head update.
func TestLogsSourceTerminatesWhenLogsCapLost(t *testing.T) {
	oneLog := protocol.NewSimpleHttpUpstreamResponse("1",
		[]byte(`[{"address":"0xa","topics":["0x1"],"removed":false}]`), protocol.JsonRpc)
	chSup, upSup, registry := logsSourceTestSetup(t, oneLog)
	registerLogsUpstream(chSup, "up1", logsCaps())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src, err := newLogsSourceBuilder(upSup, chains.ARBITRUM, registry, logsTestFilter, nil)(ctx)
	require.NoError(t, err)

	time.Sleep(50 * time.Millisecond)
	publishHead(chSup, "up1", 100, "a0", "99")
	assertRemoved(t, readWsResponse(t, src.Events), false)

	// up1 stops advertising LogsCap; the next head update terminates the source.
	registerLogsUpstream(chSup, "up1", mapset.NewThreadUnsafeSet[protocol.Cap](protocol.WsCap))
	publishHead(chSup, "up1", 101, "a1", "a0")
	r := readWsResponse(t, src.Events)
	require.NotNil(t, r.GetError(), "expected a terminal frame after LogsCap is lost")
}

// When eth_getLogs goes away on every upstream (LogsCap dropped), the feed goes
// empty and the source terminates so clients fall back to the node-backed path.
func TestLogsSourceTerminatesWhenLogsMethodGone(t *testing.T) {
	oneLog := protocol.NewSimpleHttpUpstreamResponse("1",
		[]byte(`[{"address":"0xa","topics":["0x1"],"removed":false}]`), protocol.JsonRpc)
	chSup, upSup, registry := logsSourceTestSetup(t, oneLog)
	registerLogsUpstream(chSup, "up1", logsCaps())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src, err := newLogsSourceBuilder(upSup, chains.ARBITRUM, registry, logsTestFilter, nil)(ctx)
	require.NoError(t, err)

	time.Sleep(50 * time.Millisecond)
	publishHead(chSup, "up1", 100, "a0", "99")
	assertRemoved(t, readWsResponse(t, src.Events), false)

	noLogs := mocks.NewMethodsMock()
	noLogs.On("GetSupportedMethods").Return(mapset.NewThreadUnsafeSet[string]())
	noLogs.On("HasMethod", mock.Anything).Return(false)
	state := protocol.DefaultUpstreamState(noLogs, mapset.NewThreadUnsafeSet[protocol.Cap](protocol.WsCap), "idx", nil, nil)
	state.Status = protocol.Available
	chSup.PublishUpstreamEvent(protocol.UpstreamEvent{Id: "up1", EventType: &protocol.StateUpstreamEvent{State: &state}})
	publishHead(chSup, "up1", 101, "a1", "a0")

	r := readWithin(t, src.Events, 3*time.Second)
	require.NotNil(t, r.GetError(), "expected a terminal frame after eth_getLogs is gone")
}

// An eth_getLogs failure for one block skips it without terminating the source;
// the next block's logs are still delivered.
func TestLogsSourceSkipsBlockOnGetLogsError(t *testing.T) {
	specs_utils.LoadMethodSpecs()
	chSup := test_utils.CreateChainSupervisor()
	conn := mocks.NewConnectorMock()
	conn.On("SendRequest", mock.Anything, mock.Anything).
		Return(protocol.NewTotalFailureFromErr("1", assert.AnError, protocol.JsonRpc)).Once()
	conn.On("SendRequest", mock.Anything, mock.Anything).
		Return(protocol.NewSimpleHttpUpstreamResponse("1", []byte(`[{"address":"0xa","topics":["0x1"],"removed":false}]`), protocol.JsonRpc))
	up := test_utils.TestEvmUpstream(conn, logsTestUpConfig(), logsMethodsMock(), nil)
	upSup := mocks.NewUpstreamSupervisorMock()
	upSup.On("GetChainSupervisor", chains.ARBITRUM).Return(chSup)
	upSup.On("GetUpstream", mock.Anything).Return(up).Maybe()
	registry := newLogsTestRegistry(upSup)

	registerLogsUpstream(chSup, "up1", logsCaps())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src, err := newLogsSourceBuilder(upSup, chains.ARBITRUM, registry, logsTestFilter, nil)(ctx)
	require.NoError(t, err)

	time.Sleep(50 * time.Millisecond)
	publishHead(chSup, "up1", 100, "a0", "99") // getLogs errors -> skipped
	publishHead(chSup, "up1", 101, "a1", "a0") // getLogs ok -> emitted

	// The only event is block 101's log (block 100 produced none) and the source is alive.
	assertRemoved(t, readWsResponse(t, src.Events), false)
}

// The production case end to end: the merged head comes from an upstream with
// eth_getLogs disabled, the upstream that has it reaches the block a moment
// later. Nothing is announced on the first head; the block is announced when the
// upstream that can serve it has it, and its logs come from that upstream.
func TestLogsSourceFollowsUpstreamWithMethod(t *testing.T) {
	specs_utils.LoadMethodSpecs()
	chSup := test_utils.CreateChainSupervisor()

	noLogs := mocks.NewMethodsMock()
	noLogs.On("GetSupportedMethods").Return(mapset.NewThreadUnsafeSet[string]("eth_getBlockByHash"))
	noLogs.On("HasMethod", "eth_getBlockByHash").Return(true)
	noLogs.On("HasMethod", mock.Anything).Return(false)
	fastState := protocol.DefaultUpstreamState(noLogs, mapset.NewThreadUnsafeSet[protocol.Cap](protocol.WsCap, protocol.NewHeadsCap), "idx", nil, nil)
	fastState.Status = protocol.Available
	chSup.PublishUpstreamEvent(protocol.UpstreamEvent{Id: "fast", EventType: &protocol.StateUpstreamEvent{State: &fastState}})
	registerLogsUpstream(chSup, "slow", logsCaps())

	connFast := mocks.NewConnectorMock()
	connSlow := mocks.NewConnectorMock()
	connSlow.On("SendRequest", mock.Anything, byMethod("eth_getLogs")).
		Return(protocol.NewSimpleHttpUpstreamResponse("1", []byte(`[{"address":"0xa","topics":["0x1"],"removed":false}]`), protocol.JsonRpc))
	upSup := mocks.NewUpstreamSupervisorMock()
	upSup.On("GetChainSupervisor", chains.ARBITRUM).Return(chSup)
	upSup.On("GetUpstream", "fast").Return(test_utils.TestEvmUpstream(connFast, logsTestUpConfig(), noLogs, nil)).Maybe()
	upSup.On("GetUpstream", "slow").Return(test_utils.TestEvmUpstream(connSlow, logsTestUpConfig(), logsMethodsMock(), nil)).Maybe()
	registry := newLogsTestRegistry(upSup)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src, err := newLogsSourceBuilder(upSup, chains.ARBITRUM, registry, logsTestFilter, nil)(ctx)
	require.NoError(t, err)

	time.Sleep(50 * time.Millisecond)
	publishHead(chSup, "slow", 99, "99", "98")
	assertRemoved(t, readWsResponse(t, src.Events), false) // block 99

	publishHead(chSup, "fast", 100, "a0", "99") // only the upstream without eth_getLogs has 100
	select {
	case r := <-src.Events:
		t.Fatalf("block announced before an upstream that can serve it had it: %s", r.GetMessage())
	case <-time.After(150 * time.Millisecond):
	}
	publishHead(chSup, "slow", 100, "a0", "99")
	assertRemoved(t, readWsResponse(t, src.Events), false) // block 100, served by slow

	connFast.AssertNotCalled(t, "SendRequest", mock.Anything, mock.Anything)
}

// A head whose skipped ancestor cannot be fetched is still announced (with the
// gap) and the source stays alive.
func TestLogsSourceAnnouncesHeadWhenBackfillFails(t *testing.T) {
	specs_utils.LoadMethodSpecs()
	chSup := test_utils.CreateChainSupervisor()
	conn := mocks.NewConnectorMock()
	conn.On("SendRequest", mock.Anything, byMethod("eth_getBlockByHash")).
		Return(protocol.NewTotalFailureFromErr("1", assert.AnError, protocol.JsonRpc))
	conn.On("SendRequest", mock.Anything, byMethodAndParam("eth_getLogs", "0xa2")).
		Return(protocol.NewSimpleHttpUpstreamResponse("1", []byte(`[{"address":"0xb2","topics":["0x1"],"removed":false}]`), protocol.JsonRpc))
	conn.On("SendRequest", mock.Anything, byMethod("eth_getLogs")).
		Return(protocol.NewSimpleHttpUpstreamResponse("1", []byte(`[{"address":"0xa","topics":["0x1"],"removed":false}]`), protocol.JsonRpc))
	up := test_utils.TestEvmUpstream(conn, logsTestUpConfig(), logsMethodsMock(), nil)
	upSup := mocks.NewUpstreamSupervisorMock()
	upSup.On("GetChainSupervisor", chains.ARBITRUM).Return(chSup)
	upSup.On("GetUpstream", mock.Anything).Return(up).Maybe()
	registry := newLogsTestRegistry(upSup)
	registerLogsUpstream(chSup, "up1", logsCaps())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src, err := newLogsSourceBuilder(upSup, chains.ARBITRUM, registry, logsTestFilter, nil)(ctx)
	require.NoError(t, err)

	time.Sleep(50 * time.Millisecond)
	publishHead(chSup, "up1", 100, "a0", "99")
	assertRemoved(t, readWsResponse(t, src.Events), false) // block 100

	publishHead(chSup, "up1", 102, "a2", "a1") // 101 cannot be fetched
	r := readWithin(t, src.Events, 3*time.Second)
	assertRemoved(t, r, false)
	assert.Contains(t, string(r.GetMessage()), "0xb2", "the next event is block 102's log")
}

// A head that jumps over a height gets that height backfilled by hash: its logs
// are delivered before the head's.
func TestLogsSourceBackfillsSkippedHeight(t *testing.T) {
	specs_utils.LoadMethodSpecs()
	chSup := test_utils.CreateChainSupervisor()
	conn := mocks.NewConnectorMock()
	conn.On("SendRequest", mock.Anything, byMethod("eth_getBlockByHash")).
		Return(protocol.NewSimpleHttpUpstreamResponse("1", []byte(`{"hash":"0xa1","parentHash":"0xa0","number":"0x65"}`), protocol.JsonRpc))
	conn.On("SendRequest", mock.Anything, byMethod("eth_getLogs")).
		Return(protocol.NewSimpleHttpUpstreamResponse("1", []byte(`[{"address":"0xa","topics":["0x1"],"removed":false}]`), protocol.JsonRpc))
	up := test_utils.TestEvmUpstream(conn, logsTestUpConfig(), logsMethodsMock(), nil)
	upSup := mocks.NewUpstreamSupervisorMock()
	upSup.On("GetChainSupervisor", chains.ARBITRUM).Return(chSup)
	upSup.On("GetUpstream", mock.Anything).Return(up).Maybe()
	registry := newLogsTestRegistry(upSup)

	registerLogsUpstream(chSup, "up1", logsCaps())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src, err := newLogsSourceBuilder(upSup, chains.ARBITRUM, registry, logsTestFilter, nil)(ctx)
	require.NoError(t, err)

	time.Sleep(50 * time.Millisecond)
	publishHead(chSup, "up1", 100, "a0", "99")
	assertRemoved(t, readWsResponse(t, src.Events), false) // block 100

	publishHead(chSup, "up1", 102, "a2", "a1")             // 101 was never a head
	assertRemoved(t, readWsResponse(t, src.Events), false) // block 101, backfilled
	assertRemoved(t, readWsResponse(t, src.Events), false) // block 102

	conn.AssertNumberOfCalls(t, "SendRequest", 4) // 3 x eth_getLogs + 1 x eth_getBlockByHash
}

// End to end: the only upstream announces a block before it can serve it, as
// erigon does; the source asks again and still delivers the block's logs.
func TestLogsSourceRetriesNotReadyBlock(t *testing.T) {
	specs_utils.LoadMethodSpecs()
	chSup := test_utils.CreateChainSupervisor()
	conn := mocks.NewConnectorMock()
	conn.On("SendRequest", mock.Anything, byMethod("eth_getLogs")).
		Return(protocol.NewTotalFailureFromErr("1", protocol.ResponseErrorWithMessage("block range extends beyond current head block"), protocol.JsonRpc)).Once()
	conn.On("SendRequest", mock.Anything, byMethod("eth_getLogs")).
		Return(protocol.NewSimpleHttpUpstreamResponse("1", []byte(`[{"address":"0xa","topics":["0x1"],"removed":false}]`), protocol.JsonRpc))
	up := test_utils.TestEvmUpstream(conn, logsTestUpConfig(), logsMethodsMock(), nil)
	upSup := mocks.NewUpstreamSupervisorMock()
	upSup.On("GetChainSupervisor", chains.ARBITRUM).Return(chSup)
	upSup.On("GetUpstream", mock.Anything).Return(up).Maybe()
	registry := newLogsTestRegistry(upSup)
	registerLogsUpstream(chSup, "up1", logsCaps())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src, err := newLogsSourceBuilder(upSup, chains.ARBITRUM, registry, logsTestFilter, nil)(ctx)
	require.NoError(t, err)

	time.Sleep(50 * time.Millisecond)
	publishHead(chSup, "up1", 100, "a0", "99")
	assertRemoved(t, readWsResponse(t, src.Events), false)
	conn.AssertNumberOfCalls(t, "SendRequest", 2)
}

func TestLogCacheFIFO(t *testing.T) {
	c := newLogCache(2)
	c.put("a", []*parsedLog{{raw: []byte(`1`)}})
	c.put("b", []*parsedLog{{raw: []byte(`2`)}})
	c.put("c", []*parsedLog{{raw: []byte(`3`)}}) // evicts "a"

	_, ok := c.get("a")
	assert.False(t, ok, "oldest entry should be evicted")
	got, ok := c.get("b")
	assert.True(t, ok)
	assert.Equal(t, json.RawMessage(`2`), got[0].raw)
	_, ok = c.get("c")
	assert.True(t, ok)

	// overwriting an existing key does not grow/evict
	c.put("b", []*parsedLog{{raw: []byte(`22`)}})
	got, _ = c.get("b")
	assert.Equal(t, json.RawMessage(`22`), got[0].raw)
	_, ok = c.get("c")
	assert.True(t, ok, "overwrite must not evict another entry")
}
