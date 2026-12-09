package blocks

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams/connectors"
	"github.com/drpcorg/nodecore/pkg/utils"
	"github.com/rs/zerolog/log"
)

var ethErrorsToDisable = []string{
	"bad request",
	"block not found",
	"Unknown block",
	"tag not supported on pre-merge network",
	"hex string without 0x prefix",
	"Invalid params",
	"invalid syntax",
	"invalid block number",
}

var errSafeBlockNotSupported = errors.New("safe block detection is not supported")

type safeBlockProvider interface {
	GetSafeBlock(context.Context) (protocol.Block, error)
}

type BlockProcessor interface {
	utils.Lifecycle
	Subscribe(name string) *utils.Subscription[BlockEvent]
	UpdateBlock(blockData protocol.Block, blockType protocol.BlockType)
}

type BlockEvent struct {
	Block     protocol.Block
	BlockType protocol.BlockType
}

type GenericBlockProcessor struct {
	upstreamId                     string
	connector                      connectors.ApiConnector
	chainSpecific                  BlockChainSpecific
	subManager                     *utils.SubscriptionManager[BlockEvent]
	disableSafeBlockDetection      bool
	disableFinalizedBlockDetection bool
	manualBlockChan                chan *BlockEvent
	lifecycle                      *utils.GenericLifecycle
	internalTimeout                time.Duration
	pollInterval                   time.Duration
}

func (b *GenericBlockProcessor) Running() bool {
	return b.lifecycle.Running()
}

func (b *GenericBlockProcessor) Stop() {
	log.Info().Msgf("stopping block processor of upstream '%s'", b.upstreamId)
	b.lifecycle.Stop()
}

func NewGenericBlockProcessor(
	ctx context.Context,
	upstreamId string,
	pollInterval, internalTimeout time.Duration,
	disableFinalizedBlockDetection bool,
	disableSafeBlockDetection bool,
	connector connectors.ApiConnector,
	chainSpecific BlockChainSpecific,
) *GenericBlockProcessor {
	name := fmt.Sprintf("%s_block_processor", upstreamId)
	return &GenericBlockProcessor{
		upstreamId:                     upstreamId,
		connector:                      connector,
		chainSpecific:                  chainSpecific,
		disableFinalizedBlockDetection: disableFinalizedBlockDetection,
		disableSafeBlockDetection:      disableSafeBlockDetection,
		manualBlockChan:                make(chan *BlockEvent, 100),
		subManager:                     utils.NewSubscriptionManager[BlockEvent](name),
		lifecycle:                      utils.NewGenericLifecycle(name, ctx),
		internalTimeout:                internalTimeout,
		pollInterval:                   pollInterval,
	}
}

func (b *GenericBlockProcessor) UpdateBlock(blockData protocol.Block, blockType protocol.BlockType) {
	b.manualBlockChan <- &BlockEvent{Block: blockData, BlockType: blockType}
}

func (b *GenericBlockProcessor) Subscribe(name string) *utils.Subscription[BlockEvent] {
	return b.subManager.Subscribe(name)
}

// Start begins a run. What the processor learns about the node - the last block of each
// type and the tags the node does not serve - lives inside the run, so a restarted
// processor starts over. It runs only while its upstream is admitted, which makes a restart
// a node that came back, possibly re-synced or replaced: its blocks may be lower than the
// ones seen before.
//
// The teardown it returns waits for the run's goroutines, so Stop returns only when they
// have ended. Otherwise the event loop of the previous run could still be reading the
// channel when the next run starts, take a block meant for that one and judge it by its own
// last blocks. The wait is short: a poll in flight is aborted by the run's context.
func (b *GenericBlockProcessor) Start() {
	b.lifecycle.Start(func(ctx context.Context) (func(), error) {
		b.dropQueuedBlocks()

		var loops sync.WaitGroup
		if !b.disableFinalizedBlockDetection {
			loops.Go(func() { b.pollLoop(ctx, protocol.FinalizedBlock) })
		}
		if !b.disableSafeBlockDetection {
			loops.Go(func() { b.pollLoop(ctx, protocol.SafeBlock) })
		}
		loops.Go(func() { b.blockEventLoop(ctx) })

		return loops.Wait, nil
	})
}

// dropQueuedBlocks empties the channel of what was put there while no run was reading it: a
// block handed to UpdateBlock, or one a poll sent just as the run was stopped. Such a block
// belongs to the node as it was. Read first by the new run it would pass the height check and then
// keep the lower blocks of a re-synced node out.
func (b *GenericBlockProcessor) dropQueuedBlocks() {
	for {
		select {
		case <-b.manualBlockChan:
		default:
			return
		}
	}
}

// pollLoop polls one tag until the run ends or the node turns out not to serve the tag.
func (b *GenericBlockProcessor) pollLoop(ctx context.Context, blockType protocol.BlockType) {
	if !b.poll(ctx, blockType) {
		return
	}

	ticker := time.NewTicker(b.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !b.poll(ctx, blockType) {
				return
			}
		}
	}
}

// blockEventLoop publishes a block that is the first of its type in this run or higher
// than the last one.
func (b *GenericBlockProcessor) blockEventLoop(ctx context.Context) {
	blocks := make(map[protocol.BlockType]protocol.Block)

	for {
		select {
		case <-ctx.Done():
			return
		case event := <-b.manualBlockChan:
			currentBlock, ok := blocks[event.BlockType]
			if !ok || event.Block.Height > currentBlock.Height {
				blocks[event.BlockType] = event.Block
				b.subManager.Publish(*event)
			}
		}
	}
}

// poll fetches the block of a tag once. It returns false when the node does not serve the
// tag at all, which ends the polling of that tag for this run.
func (b *GenericBlockProcessor) poll(runCtx context.Context, blockType protocol.BlockType) bool {
	ctx, cancel := context.WithTimeout(runCtx, b.internalTimeout)
	defer cancel()

	block, err := b.detectBlock(ctx, blockType)
	if err == nil {
		// the send waits for the event loop only while the run is alive: once it is stopped
		// nobody reads the channel, and a poll parked here would hold the Stop that waits
		// for it
		select {
		case b.manualBlockChan <- &BlockEvent{Block: block, BlockType: blockType}:
		case <-runCtx.Done():
		}
		return true
	}
	if runCtx.Err() != nil {
		// a cancelled probe has no verdict
		return true
	}
	log.Error().Err(err).Msgf("couldn't detect %s block of upstream %s", blockType.String(), b.upstreamId)
	return !tagNotServed(err)
}

// tagNotServed says whether the error means the node will never answer for the tag.
func tagNotServed(err error) bool {
	if errors.Is(err, errSafeBlockNotSupported) {
		return true
	}
	var respErr *protocol.ResponseError
	if !errors.As(err, &respErr) {
		return false
	}
	errStr := err.Error()
	for _, errToDisable := range ethErrorsToDisable {
		if strings.Contains(errStr, errToDisable) {
			return true
		}
	}
	return false
}

func (b *GenericBlockProcessor) detectBlock(ctx context.Context, blockType protocol.BlockType) (protocol.Block, error) {
	switch blockType {
	case protocol.FinalizedBlock:
		return b.chainSpecific.GetFinalizedBlock(ctx)
	case protocol.SafeBlock:
		safeProvider, ok := b.chainSpecific.(safeBlockProvider)
		if !ok {
			return protocol.ZeroBlock{}, fmt.Errorf("%w by chain specific %T", errSafeBlockNotSupported, b.chainSpecific)
		}
		return safeProvider.GetSafeBlock(ctx)
	default:
		return protocol.ZeroBlock{}, fmt.Errorf("unsupported block type %d", blockType)
	}
}

var _ BlockProcessor = (*GenericBlockProcessor)(nil)
