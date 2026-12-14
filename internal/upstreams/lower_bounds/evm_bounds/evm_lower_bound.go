package evm_bounds

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams/connectors"
	"github.com/drpcorg/nodecore/internal/upstreams/lower_bounds"
	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/nodecore/pkg/utils"
)

const (
	evmLowerBoundPeriod = 3 * time.Minute

	evmLowerBoundMaxOffset = 20

	// evmBareHeaderProofWindow is how many blocks past the plain bound the block detector
	// asks for a bare header
	evmBareHeaderProofWindow = 20
	// evmBareHeaderSegmentSamples is how many blocks between a bare header and the bound of
	// the body search the block detector asks for one with transactions
	evmBareHeaderSegmentSamples = 5
	// evmBareHeaderRecheckInterval is how long a plain bound whose blocks proved no bare
	// headers is left alone: a node gets replaced behind its URL
	evmBareHeaderRecheckInterval = time.Hour

	evmGoldBlockAttempts   = 3
	evmGoldBlockRetryDelay = time.Second

	evmZeroAddress = "0x0000000000000000000000000000000000000000"
)

// EvmLowerBoundDetector detects the lower bound of a single data type (block,
// state, tx or receipts) for an EVM upstream. The concrete per-type probe
// logic lives in the sibling *_bound.go files; this file holds the shared wiring:
// construction, the probe dispatcher, and the JSON-RPC call helper. Reported answers
// are preferred over probing: eth_capabilities (see capabilities.go) first, then the
// gold bound and the binary search. Proofs have their own detector in proof_bound.go.
type EvmLowerBoundDetector struct {
	*lower_bounds.LowerBoundSearchCalculator
	evmRpcClient

	capabilities *EvmCapabilities

	stateOverrideSupport atomic.Int32

	// bareHeaders is the block detector's bareHeadersVerdict, kept between cycles for those
	// that prove nothing
	bareHeaders atomic.Int32
	// bareHeaderAt is the height of the bare header behind a bareHeadersNearPlainBound verdict
	bareHeaderAt atomic.Int64
	// bareHeaderCheckedBound is the plain bound whose blocks proved no bare headers, and
	// bareHeaderCheckedAt the time of that check in unix nanoseconds: they are not asked again
	// until the bound moves or bareHeaderRecheckInterval passes
	bareHeaderCheckedBound    atomic.Int64
	bareHeaderCheckedAt       atomic.Int64
	bareHeaderRecheckInterval time.Duration
	goldBlockRetryDelay       time.Duration
}

// WithCapabilities attaches the upstream-shared eth_capabilities cache. Detectors
// without one (nil) keep the pure gold-bound/search behavior.
func (e *EvmLowerBoundDetector) WithCapabilities(capabilities *EvmCapabilities) *EvmLowerBoundDetector {
	e.capabilities = capabilities
	return e
}

func newEvmLowerBoundDetector(
	upstreamId string,
	chain *chains.ConfiguredChain,
	internalTimeout time.Duration,
	connector connectors.ApiConnector,
	boundType protocol.LowerBoundType,
	maxOffset int,
) *EvmLowerBoundDetector {
	return newEvmLowerBoundDetectorWithSupportedTypes(upstreamId, chain, internalTimeout, connector, boundType, []protocol.LowerBoundType{boundType}, maxOffset)
}

func newEvmLowerBoundDetectorWithSupportedTypes(
	upstreamId string,
	chain *chains.ConfiguredChain,
	internalTimeout time.Duration,
	connector connectors.ApiConnector,
	boundType protocol.LowerBoundType,
	supportedTypes []protocol.LowerBoundType,
	maxOffset int,
) *EvmLowerBoundDetector {
	return &EvmLowerBoundDetector{
		LowerBoundSearchCalculator: lower_bounds.NewLowerBoundSearchCalculatorWithOffset(upstreamId, boundType, supportedTypes, evmLowerBoundPeriod, maxOffset),
		evmRpcClient:               evmRpcClient{connector: connector, chain: chain, internalTimeout: internalTimeout},
		bareHeaderRecheckInterval:  evmBareHeaderRecheckInterval,
		goldBlockRetryDelay:        evmGoldBlockRetryDelay,
	}
}

func (e *EvmLowerBoundDetector) DetectLowerBound(ctx context.Context) ([]protocol.LowerBoundData, error) {
	if results, ok := e.detectFromCapabilities(ctx); ok {
		return results, nil
	}
	if results, ok := e.detectFromGoldBound(ctx); ok {
		return results, nil
	}
	if e.MainBoundType == protocol.ReceiptsBound {
		return e.DetectContiguousLowerBound(ctx, e.fetchLatestHeight, e.probeReceipts)
	}
	if e.MainBoundType == protocol.BlockBound {
		return e.detectBlockBound(ctx)
	}
	return e.LowerBoundSearchCalculator.DetectLowerBound(ctx, e.fetchLatestHeight, e.probe)
}

func (e *EvmLowerBoundDetector) probe(ctx context.Context, height int64) (bool, error) {
	switch e.MainBoundType {
	case protocol.StateBound:
		return e.hasState(ctx, height)
	case protocol.BlockBound:
		return e.hasBlock(ctx, height)
	case protocol.TxBound:
		return e.hasTx(ctx, height)
	case protocol.ReceiptsBound:
		return e.hasReceipts(ctx, height)
	default:
		return false, fmt.Errorf("unsupported EVM lower-bound type %s", e.MainBoundType.String())
	}
}

// evmRpcClient is the JSON-RPC helper shared by the EVM lower-bound detectors: one call
// with the internal timeout, no-data errors and null results mapped to "not available".
type evmRpcClient struct {
	connector       connectors.ApiConnector
	chain           *chains.ConfiguredChain
	internalTimeout time.Duration
}

func (r evmRpcClient) fetchLatestHeight(ctx context.Context) (int64, error) {
	raw, available, err := r.call(ctx, "eth_blockNumber", []any{})
	if err != nil {
		return 0, err
	}
	if !available {
		return 0, fmt.Errorf("eth_blockNumber unavailable")
	}
	return parseHexInt(raw)
}

func (r evmRpcClient) call(ctx context.Context, method string, params any) ([]byte, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, r.internalTimeout)
	defer cancel()

	request, err := protocol.NewInternalUpstreamJsonRpcRequest(method, params, r.chain.Chain)
	if err != nil {
		return nil, false, err
	}
	response := r.connector.SendRequest(ctx, request)
	if response.HasError() {
		respErr := response.GetError()
		if isEvmNoDataError(respErr) {
			return nil, false, nil
		}
		return nil, false, respErr
	}
	if isEvmNullResult(response.ResponseResult()) {
		return response.ResponseResult(), false, nil
	}
	return response.ResponseResult(), true, nil
}

var _ lower_bounds.LowerBoundDetector = (*EvmLowerBoundDetector)(nil)
var _ utils.Resetter = (*EvmLowerBoundDetector)(nil)
