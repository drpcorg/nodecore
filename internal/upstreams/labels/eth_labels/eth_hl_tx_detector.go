package eth_labels

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/bytedance/sonic"
	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams/connectors"
	"github.com/drpcorg/nodecore/internal/upstreams/labels"
	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/nodecore/pkg/utils"
	"github.com/rs/zerolog/log"
	"golang.org/x/sync/errgroup"
)

const (
	hlBlocksToCheck  = 300
	hlMaxConcurrency = 32
	mainnetAddress   = "0x2222222222222222222222222222222222222222"
)

var errHLNativeTxFound = errors.New("hl native tx found")

// ?hl=false => upstream serves native txs (include); ?hl=true => hl-node compliant (exclude).
// Word boundaries mirror dshackle so "hl=falsey" doesn't accidentally match.
var (
	hlFlagFalseRe = regexp.MustCompile(`[?&]hl=false\b`)
	hlFlagTrueRe  = regexp.MustCompile(`[?&]hl=true\b`)
)

// hlNativeTxLabelsFromUrl maps the upstream URL's ?hl= flag to routing labels,
// or nil if the flag is absent.
func hlNativeTxLabelsFromUrl(rawURL string) map[string]string {
	switch {
	case hlFlagFalseRe.MatchString(rawURL):
		return map[string]string{
			"include_hl_native_tx": "true",
			"exclude_hl_native_tx": "false",
		}
	case hlFlagTrueRe.MatchString(rawURL):
		return map[string]string{
			"exclude_hl_native_tx": "true",
			"include_hl_native_tx": "false",
		}
	default:
		return nil
	}
}

type EthHLTxLabelsDetector struct {
	upstreamId      string
	chain           chains.Chain
	connector       connectors.ApiConnector
	internalTimeout time.Duration

	detectCount atomic.Int64
}

func (e *EthHLTxLabelsDetector) DetectLabels(ctx context.Context) map[string]string {
	e.detectCount.Add(1)

	switch e.chain {
	case chains.HYPERLIQUID, chains.HYPERLIQUID_TESTNET:
	default:
		return nil
	}

	// prefer the explicit ?hl= flag from the upstream URL
	if labelsFromUrl := hlNativeTxLabelsFromUrl(e.connector.GetUrl()); labelsFromUrl != nil {
		return labelsFromUrl
	}

	// no ?hl= flag: block-scan fallback, reliable only on mainnet
	if e.chain != chains.HYPERLIQUID {
		return nil
	}

	if e.detectCount.Load()%5 != 1 {
		return nil
	}

	latest, err := e.fetchLatestBlock(ctx)
	if err != nil {
		log.Error().Err(err).Msgf("unable to get the latest block to detect HL tx status of upstream '%s'", e.upstreamId)
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, e.internalTimeout)
	defer cancel()
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(hlMaxConcurrency)

	for offset := int64(0); offset < hlBlocksToCheck; offset++ {
		g.Go(func() error {
			blockNum := new(big.Int).Sub(latest, big.NewInt(offset))
			if e.blockHasNativeTx(ctx, "0x"+blockNum.Text(16), mainnetAddress) {
				return errHLNativeTxFound // short-circuit: cancels remaining probes, a native tx has been found
			}
			return nil
		})
	}

	if errors.Is(g.Wait(), errHLNativeTxFound) {
		return map[string]string{
			"include_hl_native_tx": "true",
			"exclude_hl_native_tx": "false",
		}
	}
	return map[string]string{
		"include_hl_native_tx": "false",
		"exclude_hl_native_tx": "true",
	}
}

// Reset starts the count of calls over, so the next call scans. The detected labels of an
// upstream that returns are gone from its state, and without this they would come back
// only with the next scan, up to four calls later.
func (e *EthHLTxLabelsDetector) Reset() {
	e.detectCount.Store(0)
}

func NewEthHLTxLabelsDetector(
	upstreamId string,
	chain chains.Chain,
	internalTimeout time.Duration,
	connector connectors.ApiConnector,
) *EthHLTxLabelsDetector {
	return &EthHLTxLabelsDetector{
		upstreamId:      upstreamId,
		chain:           chain,
		connector:       connector,
		internalTimeout: internalTimeout,
	}
}

func (e *EthHLTxLabelsDetector) fetchLatestBlock(ctx context.Context) (*big.Int, error) {
	req, err := protocol.NewInternalUpstreamJsonRpcRequest("eth_blockNumber", nil, e.chain)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, e.internalTimeout)
	defer cancel()

	resp := e.connector.SendRequest(ctx, req)
	if resp.HasError() {
		return nil, resp.GetError()
	}

	respStr, err := resp.ResponseResultString()
	if err != nil {
		return nil, err
	}

	n, ok := new(big.Int).SetString(strings.TrimPrefix(strings.ToLower(respStr), "0x"), 16)
	if !ok {
		return nil, fmt.Errorf("invalid block number %s", respStr)
	}
	return n, nil
}

func (e *EthHLTxLabelsDetector) blockHasNativeTx(ctx context.Context, blockHex, nativeTxFrom string) bool {
	req, err := protocol.NewInternalUpstreamJsonRpcRequest("eth_getBlockReceipts", []any{blockHex}, e.chain)
	if err != nil {
		log.Error().Err(err).Msgf("unable to create a request eth_getBlockReceipts to detect HL tx status of upstream '%s'", e.upstreamId)
		return false
	}
	resp := e.connector.SendRequest(ctx, req)
	if resp.HasError() {
		if resp.GetError().Code != protocol.CtxErrorCode {
			log.Error().Err(resp.GetError()).Msgf("unable to detect HL tx status of upstream '%s'", e.upstreamId)
		}
		return false
	}

	var receipts []struct {
		From              string `json:"from"`
		CumulativeGasUsed string `json:"cumulativeGasUsed"`
	}
	if err := sonic.Unmarshal(resp.ResponseResult(), &receipts); err != nil {
		log.Error().Err(err).Msgf("unable to parse a HL tx status response of upstream '%s'", e.upstreamId)
		return false
	}

	for _, r := range receipts {
		// 0x2222… is only the HYPE sender; any system tx sits at the block start and uses no gas
		if r.From == nativeTxFrom || isZeroQuantity(r.CumulativeGasUsed) {
			return true
		}
	}
	return false
}

func isZeroQuantity(hex string) bool {
	digits := strings.TrimPrefix(hex, "0x")
	return digits != "" && strings.Trim(digits, "0") == ""
}

var _ labels.LabelsDetector = (*EthHLTxLabelsDetector)(nil)
var _ utils.Resetter = (*EthHLTxLabelsDetector)(nil)
