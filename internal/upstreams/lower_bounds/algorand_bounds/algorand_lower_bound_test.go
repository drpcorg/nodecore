package algorand_bounds_test

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams/lower_bounds/algorand_bounds"
	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/nodecore/pkg/test_utils/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func blockHashRound(r protocol.RequestHolder) (int64, bool) {
	if r.Method() != "GET#/v2/blocks/*/hash" {
		return 0, false
	}
	params := r.RequestParams()
	if params == nil || len(params.PathParams) != 1 {
		return 0, false
	}
	round, err := strconv.ParseInt(params.PathParams[0], 10, 64)
	return round, err == nil
}

// A remembered bound is confirmed with one probe and returned as long as its block is there,
// so a node that comes back with older blocks is seen only after the detector has forgotten.
func TestAlgorandLowerBoundDetectorResetForgetsTheBound(t *testing.T) {
	connector := mocks.NewConnectorMock()
	connector.On("SendRequest", mock.Anything, mock.MatchedBy(func(r protocol.RequestHolder) bool {
		return r.Method() == "GET#/v2/status"
	})).Return(protocol.NewHttpUpstreamResponse("1", []byte(`{"last-round":10}`), 200, protocol.Rest))
	retainedFrom := int64(5)
	connector.On("SendRequest", mock.Anything, mock.MatchedBy(func(r protocol.RequestHolder) bool {
		round, ok := blockHashRound(r)
		return ok && round >= retainedFrom
	})).Return(protocol.NewHttpUpstreamResponse("1", []byte(`{"blockHash":"hash"}`), 200, protocol.Rest))
	connector.On("SendRequest", mock.Anything, mock.MatchedBy(func(r protocol.RequestHolder) bool {
		round, ok := blockHashRound(r)
		return ok && round < retainedFrom
	})).Return(protocol.NewHttpUpstreamResponse("1", []byte(`{"message":"block not found"}`), 200, protocol.Rest))

	detector := algorand_bounds.NewAlgorandLowerBoundDetector("id", chains.GetChain("algorand-mainnet").Chain, time.Second, connector)
	detect := func() int64 {
		bounds, err := detector.DetectLowerBound(context.Background(), nil)
		require.NoError(t, err)
		require.Len(t, bounds, 1)
		require.Equal(t, protocol.StateBound, bounds[0].Type)
		return bounds[0].Bound
	}
	require.Equal(t, int64(5), detect())

	// the node comes back with older blocks
	retainedFrom = 2
	require.Equal(t, int64(5), detect(), "the remembered bound is confirmed, not searched again")

	detector.Reset()

	assert.Equal(t, int64(2), detect())
}
