package upstreams

import (
	"context"
	"errors"
	"fmt"

	mapset "github.com/deckarep/golang-set/v2"
	"github.com/drpcorg/nodecore/internal/config"
	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams/connectors"
	"github.com/drpcorg/nodecore/internal/upstreams/event_processors"
	"github.com/drpcorg/nodecore/internal/upstreams/validations"
	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/nodecore/pkg/utils"
	"github.com/drpcorg/public/pkg/methods"
	"github.com/rs/zerolog/log"
	"github.com/samber/lo"
)

type upstreamCtx struct {
	cancelFunc    context.CancelFunc
	mainLifecycle *utils.GenericLifecycle
}

// GenericUpstream is one upstream: its identity, its connectors and its lifecycle. Its
// state, the loop that changes it and the decision which processor runs live in the state
// pipeline.
type GenericUpstream struct {
	// identity, set once
	id               string
	configuredChain  *chains.ConfiguredChain
	upstreamIndexHex string
	vendorType       UpstreamVendor
	groupLabels      mapset.Set[string]
	manualBounds     mapset.Set[protocol.LowerBoundType]

	apiConnectors       []connectors.ApiConnector
	state               *upstreamStatePipeline
	processorAggregator *event_processors.UpstreamProcessorAggregator
	upstreamCtx         *upstreamCtx
}

// GenericUpstreamParams is what a test needs to build an upstream without the factory.
// A nil Processors means no processors; a nil Config is allowed.
type GenericUpstreamParams struct {
	Id                    string
	Chain                 chains.Chain
	Connectors            []connectors.ApiConnector
	Config                *config.Upstream
	Index                 string
	State                 protocol.UpstreamState
	Processors            *event_processors.UpstreamProcessorAggregator
	PauseHeadWhileSyncing bool
}

// upstreamParts is everything the two constructors hand to assembleUpstream.
type upstreamParts struct {
	// ctx is the upstream's construction context: its lifecycle and its processors are
	// built on it, and cancelFunc cancels it
	ctx        context.Context
	cancelFunc context.CancelFunc

	id              string
	configuredChain *chains.ConfiguredChain
	// conf may be nil
	conf          *config.Upstream
	indexHex      string
	vendorType    UpstreamVendor
	apiConnectors []connectors.ApiConnector

	initialState protocol.UpstreamState
	aggregator   *event_processors.UpstreamProcessorAggregator
	// pauseHeadWhileSyncing is the chain family's answer to
	// ChainSpecific.PauseHeadWhileSyncing
	pauseHeadWhileSyncing bool
}

var _ Upstream = (*GenericUpstream)(nil)

func NewGenericUpstream(
	ctx context.Context,
	cancelFunc context.CancelFunc,
	conf *config.Upstream,
	configuredChain *chains.ConfiguredChain,
	upstreamIndex int,
	creationData *upstreamCreationData,
) (*GenericUpstream, error) {
	upstreamIndexHex := fmt.Sprintf("%05x", upstreamIndex)

	initialState := protocol.DefaultUpstreamState(
		creationData.upstreamMethods,
		mapset.NewThreadUnsafeSet[protocol.Cap](),
		upstreamIndexHex,
		creationData.rt,
		creationData.autoTune,
	)
	initialState.UpstreamKey = upstreamKey(conf, configuredChain.Chain)
	// Config-defined labels are seeds: they are published before any detector runs and
	// survive when label detection is disabled, but a detector that owns the same key
	// overwrites them on its first round.
	for label, value := range conf.Labels {
		initialState.Labels.AddLabel(label, value)
	}

	specifics, err := getUpstreamSpecifics(ctx, conf, creationData.upstreamConnectorsInfo, configuredChain)
	if err != nil {
		return nil, err
	}
	headProcessor := CreateHeadProcessor(ctx, conf, creationData.upstreamConnectorsInfo.headConnector, specifics.head)
	processorAggregator := event_processors.NewUpstreamProcessorAggregator(
		[]event_processors.UpstreamStateEventProcessor{
			CreateBlockEventProcessor(ctx, conf, specifics.probe, configuredChain),
			CreateHeadEventProcessor(ctx, conf, configuredChain.Chain, headProcessor),
			CreateLowerBoundsEventProcessor(ctx, conf, specifics.probe, headProcessor),
			CreateHealthEventProcessor(ctx, conf, specifics.probe),
			CreateSettingsEventProcessor(ctx, conf, configuredChain, specifics.probe, creationData.compatibleClients),
			CreateLabelsEventProcessor(ctx, conf, specifics.probe),
			CreateMethodsEventProcessor(ctx, conf, specifics.probe),
			CreateCapEventProcessor(ctx, conf, specifics.probe, creationData.upstreamConnectorsInfo, creationData.upstreamMethods, headProcessor),
		},
	)
	initialState.Status = startingStatus(processorAggregator)

	return assembleUpstream(upstreamParts{
		ctx:                   ctx,
		cancelFunc:            cancelFunc,
		id:                    conf.Id,
		configuredChain:       configuredChain,
		conf:                  conf,
		indexHex:              upstreamIndexHex,
		vendorType:            getUpstreamVendor(conf.Connectors),
		apiConnectors:         creationData.upstreamConnectorsInfo.allConnectors,
		initialState:          initialState,
		aggregator:            processorAggregator,
		pauseHeadWhileSyncing: specifics.probe.PauseHeadWhileSyncing(),
	}), nil
}

func NewGenericUpstreamWithParams(params GenericUpstreamParams) *GenericUpstream {
	ctx, cancel := context.WithCancel(context.Background())

	processorAggregator := params.Processors
	if processorAggregator == nil {
		processorAggregator = &event_processors.UpstreamProcessorAggregator{}
	}

	return assembleUpstream(upstreamParts{
		ctx:                   ctx,
		cancelFunc:            cancel,
		id:                    params.Id,
		configuredChain:       chains.GetChain(params.Chain.String()),
		conf:                  params.Config,
		indexHex:              params.Index,
		apiConnectors:         params.Connectors,
		initialState:          params.State,
		aggregator:            processorAggregator,
		pauseHeadWhileSyncing: params.PauseHeadWhileSyncing,
	})
}

func (u *GenericUpstream) PredictLowerBound(boundType protocol.LowerBoundType, timeOffset int64) int64 {
	predicted := u.processorAggregator.PredictLowerBound(boundType, timeOffset)
	state := u.state.state()
	if state.LowerBoundsInfo != nil {
		if bound, ok := state.LowerBoundsInfo.GetLowerBound(boundType); ok && bound.Bound > predicted {
			predicted = bound.Bound
		}
	}
	return predicted
}

func (u *GenericUpstream) GetCurrentHeadHeight() uint64 {
	state := u.GetUpstreamState()
	return state.HeadData.Height
}

func (u *GenericUpstream) GetId() string {
	return u.id
}

func (u *GenericUpstream) GetChain() chains.Chain {
	return u.configuredChain.Chain
}

func (u *GenericUpstream) GetGroupLabels() mapset.Set[string] {
	if u.groupLabels == nil {
		return mapset.NewThreadUnsafeSet[string]()
	}
	return u.groupLabels
}

// Start starts the connectors, asks for a first settings verdict and starts the state loop.
// A fatal verdict means the upstream does not start. A valid one - or no settings validator
// at all - is handed to the loop as an ordinary event, so the upstream is admitted through
// the same path as one that recovers later; with any other verdict it waits, out, for the
// settings validator to report.
func (u *GenericUpstream) Start() {
	u.upstreamCtx.mainLifecycle.Start(func(ctx context.Context) (func(), error) {
		u.startConnectors(ctx)
		// release runs on the goroutine that calls Stop, so it can overlap with the state
		// loop for a moment. The context is cancelled first, and two things then keep the
		// loop from starting a processor again: it acts on no event once the context is
		// cancelled, and the processors NewGenericUpstream builds are on that same context,
		// so they refuse to start. Processors handed to NewGenericUpstreamWithParams are
		// built elsewhere and have only the first guard.
		release := func() {
			u.upstreamCtx.cancelFunc()
			u.state.stopProcessors()

			for _, connector := range u.apiConnectors {
				connector.Stop()
			}
		}

		result, hasValidator := u.processorAggregator.ValidateSettings(ctx)
		switch {
		case !hasValidator || result == validations.Valid:
			u.state.emit(&protocol.ValidUpstreamStateEvent{})
		case result == validations.FatalSettingError:
			log.Error().Msgf("failed to start upstream '%s' due to invalid upstream settings", u.id)
			return release, errors.New("invalid upstream settings")
		case result == validations.SettingsError:
			log.Warn().Msgf("non fatal settings error of upstream '%s', keep validating...", u.id)
		default:
			log.Debug().Msgf("upstream '%s' has unknown result of settings validation, skipping", u.id)
		}

		go u.state.run(ctx)
		return release, nil
	})
}

func (u *GenericUpstream) Stop() {
	u.upstreamCtx.mainLifecycle.Stop()
}

func (u *GenericUpstream) Running() bool {
	return u.upstreamCtx.mainLifecycle.Running()
}

func (u *GenericUpstream) Subscribe(name string) *utils.Subscription[protocol.UpstreamEvent] {
	return u.state.subscribe(name)
}

func (u *GenericUpstream) GetUpstreamState() protocol.UpstreamState {
	return u.state.state()
}

func (u *GenericUpstream) GetVendorType() UpstreamVendor {
	return u.vendorType
}

func (u *GenericUpstream) UpdateHead(height, slot uint64) {
	u.processorAggregator.UpdateHead(event_processors.NewHeadUpdateData(height, slot))
}

func (u *GenericUpstream) UpdateBlock(block protocol.Block, blockType protocol.BlockType) {
	u.processorAggregator.UpdateBlock(event_processors.NewGenericBlockUpdateData(block, blockType))
}

// UpdateLowerBound applies a live correction from a failed request; configured bounds win over it.
// The lower-bound processor owns the bounds; without one (no detection) the state takes it directly.
func (u *GenericUpstream) UpdateLowerBound(data protocol.LowerBoundData) {
	if u.manualBounds.Contains(data.Type) {
		return
	}
	if !u.processorAggregator.UpdateLiveLowerBound(data) {
		u.state.emit(&protocol.LowerBoundUpstreamStateEvent{Data: data})
	}
}

func (u *GenericUpstream) UpdateHeadLag(lag int64) {
	if lag < 0 {
		lag = 0
	}
	u.state.emit(&protocol.HeadLagUpstreamStateEvent{Lag: lag})
}

func (u *GenericUpstream) BanMethod(method string) {
	u.state.emit(&protocol.BanMethodUpstreamStateEvent{Method: method})
}

func (u *GenericUpstream) GetConnector(connectorType specs.ApiConnectorType) connectors.ApiConnector {
	connector, _ := lo.Find(u.apiConnectors, func(item connectors.ApiConnector) bool {
		return item.GetType() == connectorType
	})
	return connector
}

func (u *GenericUpstream) GetHashIndex() string {
	return u.upstreamIndexHex
}

func (u *GenericUpstream) startConnectors(_ context.Context) {
	// Capabilities derived from connector state (WsCap, NewHeads/Logs, PendingTx) are
	// now produced by the cap pipeline (caps.CapProcessor + CapDetectors), which
	// subscribes to the connectors' state streams itself. Here we only start them.
	for _, connector := range u.apiConnectors {
		connector.Start()
	}
}

// assembleUpstream is where both constructors end: it builds the rules, the reducer with
// its table of handlers, the processors' requirements and the pipeline, and puts the
// upstream together.
func assembleUpstream(parts upstreamParts) *GenericUpstream {
	var methodsConfig *config.MethodsConfig
	if parts.conf != nil {
		methodsConfig = parts.conf.Methods
	}
	connectorTypes := lo.Map(parts.apiConnectors, func(item connectors.ApiConnector, _ int) specs.ApiConnectorType {
		return item.GetType()
	})

	availability := newAvailabilityRule(parts.initialState.Status, parts.configuredChain.Settings.Lags.Syncing)
	upstreamMethods := newMethodsRule(
		parts.id,
		chains.GetMethodSpecNameByChain(parts.configuredChain.Chain),
		methodsConfig,
		connectorTypes,
	)
	pipeline := newUpstreamStatePipeline(
		parts.id,
		parts.configuredChain.Chain,
		parts.initialState,
		newUpstreamStateReducer(parts.id, availability, upstreamMethods),
		parts.aggregator,
		newProcessorRequirements(parts.pauseHeadWhileSyncing),
	)

	mainLifecycle := utils.NewGenericLifecycle(fmt.Sprintf("%s_main_upstream", parts.id), parts.ctx)
	return &GenericUpstream{
		id:                  parts.id,
		configuredChain:     parts.configuredChain,
		upstreamIndexHex:    parts.indexHex,
		vendorType:          parts.vendorType,
		groupLabels:         groupLabelsFromConfig(parts.conf),
		manualBounds:        manualBoundTypesFromConfig(parts.conf),
		apiConnectors:       parts.apiConnectors,
		state:               pipeline,
		processorAggregator: parts.aggregator,
		upstreamCtx:         newUpstreamCtx(parts.cancelFunc, mainLifecycle),
	}
}

func newUpstreamCtx(cancelFunc context.CancelFunc, mainLifecycle *utils.GenericLifecycle) *upstreamCtx {
	return &upstreamCtx{
		cancelFunc:    cancelFunc,
		mainLifecycle: mainLifecycle,
	}
}

// manualBoundTypesFromConfig lists the bound types the config sets by hand.
func manualBoundTypesFromConfig(conf *config.Upstream) mapset.Set[protocol.LowerBoundType] {
	types := mapset.NewThreadUnsafeSet[protocol.LowerBoundType]()
	if conf == nil {
		return types
	}
	for name := range conf.LowerBounds {
		if boundType, ok := protocol.ParseLowerBoundType(name); ok {
			types.Add(boundType)
		}
	}
	return types
}

// groupLabelsFromConfig builds the immutable set of config-defined group-labels
// once at upstream construction so label-balancing lookups are O(1).
func groupLabelsFromConfig(conf *config.Upstream) mapset.Set[string] {
	if conf == nil {
		return mapset.NewThreadUnsafeSet[string]()
	}
	return mapset.NewThreadUnsafeSet(conf.GroupLabels...)
}
