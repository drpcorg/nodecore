package upstreams_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	mapset "github.com/deckarep/golang-set/v2"
	"github.com/drpcorg/nodecore/internal/config"
	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams"
	"github.com/drpcorg/nodecore/internal/upstreams/chains_specific/evm_specific"
	"github.com/drpcorg/nodecore/internal/upstreams/connectors"
	"github.com/drpcorg/nodecore/internal/upstreams/event_processors"
	"github.com/drpcorg/nodecore/internal/upstreams/methods"
	"github.com/drpcorg/nodecore/internal/upstreams/validations"
	"github.com/drpcorg/nodecore/pkg/blockchain"
	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/nodecore/pkg/test_utils/mocks"
	"github.com/drpcorg/nodecore/pkg/test_utils/specs_utils"
	"github.com/drpcorg/nodecore/pkg/utils"
	specs "github.com/drpcorg/public/pkg/methods"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestGenericUpstreamStart_WithoutProcessors_PublishesAvailableState(t *testing.T) {
	upstream, emit, sub := newTestGenericUpstream(t, nil, nil, nil)

	t.Cleanup(upstream.Stop)

	startUpstream(t, upstream, sub)
	expectedState := protocol.DefaultUpstreamState(
		mustNewUpstreamMethods(t, nil),
		mapset.NewThreadUnsafeSet[protocol.Cap](),
		"00012",
		nil,
		nil,
	)
	expectedState.Status = protocol.Available

	assert.Equal(t, "id", upstream.GetId())
	assert.Equal(t, chains.ETHEREUM, upstream.GetChain())
	assert.Equal(t, "00012", upstream.GetHashIndex())
	assertUpstreamStateMatches(t, expectedState, upstream.GetUpstreamState())

	emit(&protocol.StatusUpstreamStateEvent{Status: protocol.Unavailable})
	event := nextUpstreamEvent(t, sub)
	expectedState.Status = protocol.Unavailable
	assertStateEventMatches(t, event, expectedState)
	assertUpstreamStateMatches(t, expectedState, upstream.GetUpstreamState())
}

func TestGenericUpstreamStop_StopsRunningLifecycle(t *testing.T) {
	upstream, _, _ := newTestGenericUpstream(t, nil, nil, nil)

	upstream.Start()
	require.True(t, upstream.Running())

	upstream.Stop()

	assert.False(t, upstream.Running())
}

// Stop's teardown - cancelling the upstream context, stopping processors and connectors -
// belongs to the running→stopped transition: a second Stop finds nothing to do and must not
// run it again.
func TestGenericUpstreamStop_TeardownRunsOnce(t *testing.T) {
	connector := mocks.NewConnectorMock()
	connector.On("Start").Return()
	connector.On("Stop").Return()
	upstream, _, _ := newTestGenericUpstream(t, nil, []*mocks.ConnectorMock{connector}, nil)

	upstream.Start()
	upstream.Stop()
	upstream.Stop()

	connector.AssertNumberOfCalls(t, "Stop", 1)
}

func TestGenericUpstream_UpdatesHeadState(t *testing.T) {
	upstream, emit, sub := newTestGenericUpstream(t, nil, nil, nil)

	t.Cleanup(upstream.Stop)

	startUpstream(t, upstream, sub)

	headData := protocol.NewBlockWithHeight(123)
	emit(&protocol.HeadUpstreamStateEvent{HeadData: headData})

	event := nextUpstreamEvent(t, sub)
	expectedState := protocol.DefaultUpstreamState(
		mustNewUpstreamMethods(t, nil),
		mapset.NewThreadUnsafeSet[protocol.Cap](),
		"00012",
		nil,
		nil,
	)
	expectedState.Status = protocol.Available
	expectedState.HeadData = headData
	assertHeadEventMatches(t, event, expectedState)
	assertUpstreamStateMatches(t, expectedState, upstream.GetUpstreamState())
}

func TestGenericUpstreamBanMethod_BansAndUnbansMethod(t *testing.T) {
	loadMethodSpecs(t)

	upConfig := newUpstreamConfig(&config.MethodsConfig{BanDuration: 20 * time.Millisecond})
	upstream, _, sub := newTestGenericUpstream(t, upConfig, nil, nil)

	t.Cleanup(upstream.Stop)

	startUpstream(t, upstream, sub)
	expectedInitialState := protocol.DefaultUpstreamState(
		mustNewUpstreamMethods(t, upConfig.Methods),
		mapset.NewThreadUnsafeSet[protocol.Cap](),
		"00012",
		nil,
		nil,
	)
	expectedInitialState.Status = protocol.Available
	assertUpstreamStateMatches(t, expectedInitialState, upstream.GetUpstreamState())

	upstream.BanMethod("eth_call")

	event := nextUpstreamEvent(t, sub)
	expectedBannedState := protocol.DefaultUpstreamState(
		mustNewUpstreamMethods(t, &config.MethodsConfig{
			BanDuration:    upConfig.Methods.BanDuration,
			EnableMethods:  upConfig.Methods.EnableMethods,
			DisableMethods: []string{"eth_call"},
		}),
		mapset.NewThreadUnsafeSet[protocol.Cap](),
		"00012",
		nil,
		nil,
	)
	expectedBannedState.Status = protocol.Available
	assertStateEventMatches(t, event, expectedBannedState)
	assertUpstreamStateMatches(t, expectedBannedState, upstream.GetUpstreamState())

	event = nextUpstreamEvent(t, sub)
	assertStateEventMatches(t, event, expectedInitialState)
	assertUpstreamStateMatches(t, expectedInitialState, upstream.GetUpstreamState())
}

func TestGenericUpstreamGetConnector_ReturnsMatchingConnector(t *testing.T) {
	httpConnector := mocks.NewConnectorMockWithType(specs.JsonRpcConnector)
	wsConnector := mocks.NewConnectorMockWithType(specs.WebsocketConnector)

	upstream, _, _ := newTestGenericUpstream(t, nil, []*mocks.ConnectorMock{httpConnector, wsConnector}, nil)

	assert.Same(t, httpConnector, upstream.GetConnector(specs.JsonRpcConnector))
	assert.Same(t, wsConnector, upstream.GetConnector(specs.WebsocketConnector))
	assert.Nil(t, upstream.GetConnector(specs.RestConnector))
}

func TestGenericUpstreamUpdateHead_DelegatesToHeadProcessor(t *testing.T) {
	headProcessor := mocks.NewHeadProcessorMock()
	headProcessor.On("UpdateHead", uint64(100), uint64(7)).Once()

	headEventProcessor := event_processors.NewHeadEventProcessor(context.Background(), "id", chains.ETHEREUM, headProcessor)
	aggregator := event_processors.NewUpstreamProcessorAggregator([]event_processors.UpstreamStateEventProcessor{headEventProcessor})
	upstream, _, _ := newTestGenericUpstream(t, nil, nil, aggregator)

	upstream.UpdateHead(100, 7)

	headProcessor.AssertExpectations(t)
}

func TestGenericUpstreamUpdateHead_DelegatesToBlockProcessor(t *testing.T) {
	blockProcessor := mocks.NewBlockProcessorMock()
	blockData := protocol.NewBlock(uint64(1002), 0, blockchain.EmptyHash, blockchain.EmptyHash)
	blockProcessor.On("UpdateBlock", blockData, protocol.FinalizedBlock).Once()

	blockEventProcessor := event_processors.NewGenericBlockEventProcessor(context.Background(), "id", chains.ETHEREUM, blockProcessor)
	aggregator := event_processors.NewUpstreamProcessorAggregator([]event_processors.UpstreamStateEventProcessor{blockEventProcessor})
	upstream, _, _ := newTestGenericUpstream(t, nil, nil, aggregator)

	upstream.UpdateBlock(blockData, protocol.FinalizedBlock)

	blockProcessor.AssertExpectations(t)
}

// A start that fails on fatal settings has already started the connectors; it must release
// them itself, since Stop will never run for a lifecycle that never became running. The
// upstream context goes with them, so a second Start cannot bring the connectors back.
func TestGenericUpstreamStart_WithFatalSettingsValidation_ReleasesConnectors(t *testing.T) {
	validator := mocks.NewSettingsValidatorMock()
	validator.On("Validate", mock.Anything).Return(validations.FatalSettingError)
	connector := mocks.NewConnectorMock()
	connector.On("Start").Return()
	connector.On("Stop").Return()

	upConfig := newUpstreamConfig(&config.MethodsConfig{BanDuration: 20 * time.Millisecond})
	settingsProcessor := event_processors.NewGenericSettingsEventProcessor(
		context.Background(),
		"id",
		testUpstreamOptions(),
		validations.NewSettingsValidationProcessor([]validations.Validator[validations.ValidationSettingResult]{validator}),
	)
	aggregator := event_processors.NewUpstreamProcessorAggregator([]event_processors.UpstreamStateEventProcessor{settingsProcessor})
	upstream, _, _ := newTestGenericUpstream(t, upConfig, []*mocks.ConnectorMock{connector}, aggregator)

	upstream.Start()
	connector.AssertNumberOfCalls(t, "Stop", 1)
	assert.False(t, upstream.Running())

	upstream.Start()
	connector.AssertNumberOfCalls(t, "Start", 1)
	upstream.Stop()
	connector.AssertNumberOfCalls(t, "Stop", 1)
}

func TestGenericUpstreamStart_WithFatalSettingsValidation_DoesNotRun(t *testing.T) {
	validator := mocks.NewSettingsValidatorMock()
	validator.On("Validate", mock.Anything).Return(validations.FatalSettingError).Once()

	upConfig := newUpstreamConfig(&config.MethodsConfig{BanDuration: 20 * time.Millisecond})
	settingsProcessor := event_processors.NewGenericSettingsEventProcessor(
		context.Background(),
		"id",
		testUpstreamOptions(),
		validations.NewSettingsValidationProcessor([]validations.Validator[validations.ValidationSettingResult]{validator}),
	)
	aggregator := event_processors.NewUpstreamProcessorAggregator([]event_processors.UpstreamStateEventProcessor{settingsProcessor})
	upstream, _, _ := newTestGenericUpstream(t, upConfig, nil, aggregator)

	upstream.Start()

	assert.False(t, upstream.Running())
	validator.AssertExpectations(t)
}

func TestGenericUpstreamStart_WithSettingsError_KeepsRunningWithoutPublishingState(t *testing.T) {
	validator := mocks.NewSettingsValidatorMock()
	validator.On("Validate", mock.Anything).Return(validations.SettingsError)

	settingsProcessor := event_processors.NewGenericSettingsEventProcessor(
		context.Background(),
		"id",
		testUpstreamOptions(),
		validations.NewSettingsValidationProcessor([]validations.Validator[validations.ValidationSettingResult]{validator}),
	)
	aggregator := event_processors.NewUpstreamProcessorAggregator([]event_processors.UpstreamStateEventProcessor{settingsProcessor})
	upstream, _, sub := newTestGenericUpstream(t, nil, nil, aggregator)

	t.Cleanup(upstream.Stop)

	upstream.Start()

	assert.True(t, upstream.Running())
	assertNoUpstreamEvent(t, sub)

	// nothing is published until the settings turn valid
	upstream.Emit(&protocol.ValidUpstreamStateEvent{})
	assert.IsType(t, &protocol.ValidUpstreamEvent{}, nextUpstreamEvent(t, sub).EventType)
}

func TestGenericUpstream_HeadLagDrivesSyncing(t *testing.T) {
	// The test upstream is on ethereum, whose syncing lag threshold is 6.
	upstream, _, sub := newTestGenericUpstream(t, nil, nil, nil)
	t.Cleanup(upstream.Stop)
	startUpstream(t, upstream, sub)

	// setLag beyond the threshold downgrades the derived status to Syncing while
	// preserving the base availability.
	upstream.UpdateHeadLag(100)
	event := nextUpstreamEvent(t, sub)
	stateEvent, ok := event.EventType.(*protocol.StateUpstreamEvent)
	require.True(t, ok)
	assert.Equal(t, protocol.Syncing, stateEvent.State.Status)
	assert.Equal(t, protocol.Syncing, upstream.GetUpstreamState().Status)

	// setLag back within the threshold restores Available (recovery).
	upstream.UpdateHeadLag(1)
	event = nextUpstreamEvent(t, sub)
	stateEvent, ok = event.EventType.(*protocol.StateUpstreamEvent)
	require.True(t, ok)
	assert.Equal(t, protocol.Available, stateEvent.State.Status)
	assert.Equal(t, protocol.Available, upstream.GetUpstreamState().Status)

	upstream.UpdateHeadLag(100)
	_ = nextUpstreamEvent(t, sub)
	upstream.UpdateHeadLag(-5)
	_ = nextUpstreamEvent(t, sub)
	assert.Equal(t, protocol.Available, upstream.GetUpstreamState().Status, "a negative lag counts as no lag")
}

func TestGenericUpstream_ProbeSyncingPausesHead(t *testing.T) {
	headProcessor := newHeadProcessorStub()
	aggregator := event_processors.NewUpstreamProcessorAggregator([]event_processors.UpstreamStateEventProcessor{headProcessor})
	upstream, emit, sub := newTestGenericUpstreamWithHeadPause(t, nil, nil, aggregator, true)
	t.Cleanup(upstream.Stop)
	startUpstream(t, upstream, sub)
	// admission brings the head up once
	assert.Equal(t, int32(1), headProcessor.starts.Load())

	// the probe says syncing: the head is stopped before the status is published
	emit(&protocol.StatusUpstreamStateEvent{Status: protocol.Syncing})
	_ = nextUpstreamEvent(t, sub)
	assert.Equal(t, int32(1), headProcessor.stops.Load())

	// a repeated syncing verdict changes nothing
	emit(&protocol.StatusUpstreamStateEvent{Status: protocol.Syncing})
	assertNoUpstreamEvent(t, sub)
	assert.Equal(t, int32(1), headProcessor.stops.Load())

	// synced again: the head is started
	emit(&protocol.StatusUpstreamStateEvent{Status: protocol.Available})
	_ = nextUpstreamEvent(t, sub)
	assert.Equal(t, int32(2), headProcessor.starts.Load())

	// any non-syncing verdict resumes, Immature included
	emit(&protocol.StatusUpstreamStateEvent{Status: protocol.Syncing})
	_ = nextUpstreamEvent(t, sub)
	assert.Equal(t, int32(2), headProcessor.stops.Load())
	emit(&protocol.StatusUpstreamStateEvent{Status: protocol.Immature})
	_ = nextUpstreamEvent(t, sub)
	assert.Equal(t, int32(3), headProcessor.starts.Load())
}

func TestGenericUpstream_LagSyncingDoesNotPauseHead(t *testing.T) {
	headProcessor := newHeadProcessorStub()
	aggregator := event_processors.NewUpstreamProcessorAggregator([]event_processors.UpstreamStateEventProcessor{headProcessor})
	upstream, _, sub := newTestGenericUpstreamWithHeadPause(t, nil, nil, aggregator, true)
	t.Cleanup(upstream.Stop)
	startUpstream(t, upstream, sub)

	// the lag observer downgrades the status to Syncing, but that is not the probe's verdict
	upstream.UpdateHeadLag(100)
	event := nextUpstreamEvent(t, sub)
	stateEvent, ok := event.EventType.(*protocol.StateUpstreamEvent)
	require.True(t, ok)
	require.Equal(t, protocol.Syncing, stateEvent.State.Status)

	assert.Equal(t, int32(0), headProcessor.stops.Load())
}

func TestGenericUpstream_ProbeSyncingKeepsHeadWithoutPauseFlag(t *testing.T) {
	headProcessor := newHeadProcessorStub()
	aggregator := event_processors.NewUpstreamProcessorAggregator([]event_processors.UpstreamStateEventProcessor{headProcessor})
	upstream, emit, sub := newTestGenericUpstreamWithHeadPause(t, nil, nil, aggregator, false)
	t.Cleanup(upstream.Stop)
	startUpstream(t, upstream, sub)

	emit(&protocol.StatusUpstreamStateEvent{Status: protocol.Syncing})
	_ = nextUpstreamEvent(t, sub)
	require.Equal(t, protocol.Syncing, upstream.GetUpstreamState().Status)

	assert.Equal(t, int32(0), headProcessor.stops.Load())
}

// headProcessorStub is a stateful head event processor: it remembers whether it is running
// and counts its real starts and stops.
type headProcessorStub struct {
	running atomic.Bool
	starts  atomic.Int32
	stops   atomic.Int32
}

func newHeadProcessorStub() *headProcessorStub {
	return &headProcessorStub{}
}

func (h *headProcessorStub) Start() {
	if h.running.CompareAndSwap(false, true) {
		h.starts.Add(1)
	}
}

func (h *headProcessorStub) Stop() {
	if h.running.CompareAndSwap(true, false) {
		h.stops.Add(1)
	}
}

func (h *headProcessorStub) Running() bool {
	return h.running.Load()
}

func (h *headProcessorStub) SetEmitter(event_processors.Emitter) {}

func (h *headProcessorStub) Type() event_processors.EventProcessorType {
	return event_processors.HeadEventProcessorType
}

func newTestGenericUpstream(
	t *testing.T,
	upConfig *config.Upstream,
	connectorMocks []*mocks.ConnectorMock,
	aggregator *event_processors.UpstreamProcessorAggregator,
) (*upstreams.GenericUpstream, func(protocol.AbstractUpstreamStateEvent), *utils.Subscription[protocol.UpstreamEvent]) {
	t.Helper()
	return newTestGenericUpstreamWithHeadPause(t, upConfig, connectorMocks, aggregator, false)
}

func newTestGenericUpstreamWithHeadPause(
	t *testing.T,
	upConfig *config.Upstream,
	connectorMocks []*mocks.ConnectorMock,
	aggregator *event_processors.UpstreamProcessorAggregator,
	pauseHeadWhileSyncing bool,
) (*upstreams.GenericUpstream, func(protocol.AbstractUpstreamStateEvent), *utils.Subscription[protocol.UpstreamEvent]) {
	t.Helper()
	loadMethodSpecs(t)

	if upConfig == nil {
		upConfig = newUpstreamConfig(&config.MethodsConfig{BanDuration: 20 * time.Millisecond})
	}

	upstreamMethods, err := methods.NewUpstreamMethods("eth", upConfig.Methods, nil)
	require.NoError(t, err)

	apiConnectors := make([]connectors.ApiConnector, 0, len(connectorMocks))
	for _, connector := range connectorMocks {
		apiConnectors = append(apiConnectors, connector)
	}

	upstream := upstreams.NewGenericUpstreamWithParams(upstreams.GenericUpstreamParams{
		Id:         "id",
		Chain:      chains.ETHEREUM,
		Connectors: apiConnectors,
		Config:     upConfig,
		Index:      "00012",
		State: protocol.DefaultUpstreamState(
			upstreamMethods,
			mapset.NewThreadUnsafeSet[protocol.Cap](),
			"00012",
			nil,
			nil,
		),
		Processors:            aggregator,
		PauseHeadWhileSyncing: pauseHeadWhileSyncing,
	})

	sub := upstream.Subscribe(t.Name())

	return upstream, upstream.Emit, sub
}

func newUpstreamConfig(methodsConfig *config.MethodsConfig) *config.Upstream {
	if methodsConfig == nil {
		methodsConfig = &config.MethodsConfig{BanDuration: 20 * time.Millisecond}
	}

	return &config.Upstream{
		Id:      "id",
		Methods: methodsConfig,
		Options: testUpstreamOptions(),
	}
}

// startUpstream calls upstream.Start() and drains the ValidUpstreamEvent the upstream
// publishes when its state loop admits it, which carries the initial state. Processors are
// started before that event is published, so a test may assert on them right after. Tests
// that exercise post-Start event flows use this so the announcement doesn't masquerade as
// their expected event.
func startUpstream(t *testing.T, upstream *upstreams.GenericUpstream, sub *utils.Subscription[protocol.UpstreamEvent]) {
	t.Helper()
	upstream.Start()
	event := nextUpstreamEvent(t, sub)
	_, ok := event.EventType.(*protocol.ValidUpstreamEvent)
	require.Truef(t, ok, "expected ValidUpstreamEvent after Start, got: %T", event.EventType)
}

func nextUpstreamEvent(t *testing.T, sub *utils.Subscription[protocol.UpstreamEvent]) protocol.UpstreamEvent {
	t.Helper()

	select {
	case event := <-sub.Events:
		return event
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for upstream event")
		return protocol.UpstreamEvent{}
	}
}

func assertStateEventMatches(t *testing.T, event protocol.UpstreamEvent, expected protocol.UpstreamState) {
	t.Helper()

	stateEvent, ok := event.EventType.(*protocol.StateUpstreamEvent)
	require.True(t, ok)
	assertUpstreamStateMatches(t, expected, *stateEvent.State)
}

func assertHeadEventMatches(t *testing.T, event protocol.UpstreamEvent, expected protocol.UpstreamState) {
	t.Helper()

	headEvent, ok := event.EventType.(*protocol.HeadUpstreamEvent)
	require.True(t, ok)
	assert.Equal(t, expected.Status, headEvent.Status)
	assert.True(t, expected.HeadData.Equals(headEvent.Head))
}

func assertUpstreamStateMatches(t *testing.T, expected, actual protocol.UpstreamState) {
	t.Helper()

	assert.Equal(t, expected.Status, actual.Status)
	assert.Equal(t, expected.HeadData, actual.HeadData)
	assert.Equal(t, expected.UpstreamIndex, actual.UpstreamIndex)
	assert.Equal(t, expected.RateLimiterBudget, actual.RateLimiterBudget)
	assert.Equal(t, expected.AutoTuneRateLimiter, actual.AutoTuneRateLimiter)
	assert.Equal(t, expected.BlockInfo.GetBlocks(), actual.BlockInfo.GetBlocks())
	assert.ElementsMatch(t, expected.LowerBoundsInfo.GetAllBounds(), actual.LowerBoundsInfo.GetAllBounds())
	assert.Equal(t, expected.Labels.GetAllLabels(), actual.Labels.GetAllLabels())
	assert.True(t, expected.Caps.Equal(actual.Caps))
	assert.True(t, expected.UpstreamMethods.GetSupportedMethods().Equal(actual.UpstreamMethods.GetSupportedMethods()))
}

func assertNoUpstreamEvent(t *testing.T, sub *utils.Subscription[protocol.UpstreamEvent]) {
	t.Helper()

	select {
	case event := <-sub.Events:
		t.Fatalf("unexpected upstream event: %#v", event)
	case <-time.After(60 * time.Millisecond):
	}
}

func loadMethodSpecs(t *testing.T) {
	t.Helper()

	specs_utils.LoadMethodSpecs()
}

func mustNewUpstreamMethods(t *testing.T, methodsConfig *config.MethodsConfig) methods.Methods {
	t.Helper()
	loadMethodSpecs(t)

	if methodsConfig == nil {
		methodsConfig = &config.MethodsConfig{}
	}

	upstreamMethods, err := methods.NewUpstreamMethods("eth", methodsConfig, nil)
	require.NoError(t, err)
	return upstreamMethods
}

func TestGenericUpstreamStartsMethodsDetectionAndNarrowsTheMethodSet(t *testing.T) {
	methodsProcessor := mocks.NewMethodsProcessorMock()
	// the admission round asks once; no detector has an answer yet
	methodsProcessor.On("DetectOnce", mock.Anything).Return(nil, false)
	methodsProcessor.On("Start").Return()
	methodsProcessor.On("Subscribe", "id_methods").Return()
	methodsProcessor.On("Stop").Return()

	upConfig := newUpstreamConfig(&config.MethodsConfig{BanDuration: 20 * time.Millisecond})
	methodsEventProcessor := event_processors.NewMethodsEventProcessor(context.Background(), upConfig.Id, methodsProcessor)
	require.NotNil(t, methodsEventProcessor)

	aggregator := event_processors.NewUpstreamProcessorAggregator(
		[]event_processors.UpstreamStateEventProcessor{methodsEventProcessor},
	)

	upstream, _, sub := newTestGenericUpstream(t, upConfig, nil, aggregator)
	t.Cleanup(upstream.Stop)

	startUpstream(t, upstream, sub)

	// processors are started before the upstream announces its admission
	require.True(t, methodsEventProcessor.Running(), "admission must start the methods event processor")

	before := upstream.GetUpstreamState().UpstreamMethods.GetSupportedMethods()
	require.True(t, before.ContainsOne("trace_block"), "the upstream starts with the full spec set")

	methodsProcessor.Publish(mapset.NewThreadUnsafeSet[string]("trace_block"))

	require.Eventually(t, func() bool {
		supported := upstream.GetUpstreamState().UpstreamMethods.GetSupportedMethods()
		// Locally-served methods are never detectable, so they must survive regardless.
		return !supported.ContainsOne("trace_block") &&
			supported.ContainsOne("net_version") &&
			supported.ContainsOne("eth_chainId")
	}, 2*time.Second, 10*time.Millisecond)

	// Not AssertExpectations: Stop is registered so the t.Cleanup teardown does not panic
	// on an unexpected call, but that teardown runs after this body, so Stop has not been
	// called yet here. MethodsEventProcessor's own test covers the Stop delegation.
	methodsProcessor.AssertCalled(t, "Start")
	methodsProcessor.AssertCalled(t, "Subscribe", "id_methods")
}

func TestCreateMethodsEventProcessorRespectsTheOption(t *testing.T) {
	loadMethodSpecs(t)

	build := func(disabled bool) event_processors.UpstreamStateEventProcessor {
		conf := newUpstreamConfig(&config.MethodsConfig{BanDuration: 20 * time.Millisecond})
		conf.Options.DisableMethodsDetection = new(disabled)

		connector := mocks.NewConnectorMock()
		connector.On("GetType").Return(specs.JsonRpcConnector).Maybe()

		chainSpecific := evm_specific.NewEvmChainSpecific(
			context.Background(),
			conf.Id,
			connector,
			[]connectors.ApiConnector{connector},
			chains.GetChain(chains.ETHEREUM.String()),
			time.Second,
			conf.Options,
			nil,
		)

		return upstreams.CreateMethodsEventProcessor(context.Background(), conf, chainSpecific)
	}

	assert.Nil(t, build(true), "the option must switch the whole pipeline off")
	assert.NotNil(t, build(false))
}

func TestNewGenericUpstreamWithParams_ConstructsFromIdAndChainOnly(t *testing.T) {
	upstream := upstreams.NewGenericUpstreamWithParams(upstreams.GenericUpstreamParams{Id: "bare", Chain: chains.ETHEREUM})

	assert.Equal(t, "bare", upstream.GetId())
	assert.Equal(t, chains.ETHEREUM, upstream.GetChain())
	assert.Equal(t, 0, upstream.GetGroupLabels().Cardinality())
	assert.Equal(t, uint64(0), upstream.GetCurrentHeadHeight())
}

// A return is a first start again: the syncing verdict the upstream was removed with is
// forgotten, so on a chain that pauses its head while syncing the head runs until the next
// verdict says syncing.
func TestGenericUpstream_ReturningUpstreamForgetsTheSyncingVerdict(t *testing.T) {
	headProcessor := newHeadProcessorStub()
	aggregator := event_processors.NewUpstreamProcessorAggregator([]event_processors.UpstreamStateEventProcessor{headProcessor})
	upstream, emit, sub := newTestGenericUpstreamWithHeadPause(t, nil, nil, aggregator, true)
	t.Cleanup(upstream.Stop)
	startUpstream(t, upstream, sub)

	emit(&protocol.StatusUpstreamStateEvent{Status: protocol.Syncing})
	_ = nextUpstreamEvent(t, sub)
	require.False(t, headProcessor.Running())
	emit(&protocol.FatalErrorUpstreamStateEvent{})
	_ = nextUpstreamEvent(t, sub)
	emit(&protocol.ValidUpstreamStateEvent{})
	returned, ok := nextUpstreamEvent(t, sub).EventType.(*protocol.ValidUpstreamEvent)
	require.True(t, ok)
	assert.Equal(t, protocol.Available, returned.State.Status)
	assert.Equal(t, int32(2), headProcessor.starts.Load(), "the syncing verdict is forgotten")
	assert.True(t, headProcessor.Running())

	emit(&protocol.StatusUpstreamStateEvent{Status: protocol.Syncing})
	_ = nextUpstreamEvent(t, sub)
	assert.False(t, headProcessor.Running())
}

func TestGenericUpstream_ReturningUpstreamPublishesItsInitialState(t *testing.T) {
	upstream, emit, sub := newAdmissionTestUpstream(t, nil, protocol.Available)
	t.Cleanup(upstream.Stop)
	startUpstream(t, upstream, sub)

	emit(&protocol.LabelsUpstreamStateEvent{Labels: lo.T2("client_type", "geth")})
	_ = nextUpstreamEvent(t, sub)
	emit(&protocol.LowerBoundUpstreamStateEvent{Data: protocol.NewLowerBoundDataNow(100, protocol.StateBound)})
	_ = nextUpstreamEvent(t, sub)
	emit(&protocol.FatalErrorUpstreamStateEvent{})
	require.IsType(t, &protocol.RemoveUpstreamEvent{}, nextUpstreamEvent(t, sub).EventType)

	emit(&protocol.ValidUpstreamStateEvent{})

	returned, ok := nextUpstreamEvent(t, sub).EventType.(*protocol.ValidUpstreamEvent)
	require.True(t, ok)
	region, ok := returned.State.Labels.GetLabel("region")
	assert.True(t, ok, "a label from the config is part of the initial state")
	assert.Equal(t, "eu", region)
	_, ok = returned.State.Labels.GetLabel("client_type")
	assert.False(t, ok, "a detected label is forgotten")
	_, ok = returned.State.LowerBoundsInfo.GetLowerBound(protocol.StateBound)
	assert.False(t, ok, "a detected lower bound is forgotten")
}

// admissionChecks is the three processors of the admission round with mocked answers.
type admissionChecks struct {
	aggregator       *event_processors.UpstreamProcessorAggregator
	labelsProcessor  *mocks.LabelsProcessorMock
	methodsProcessor *mocks.MethodsProcessorMock
}

func newAdmissionChecks(t *testing.T, health protocol.AvailabilityStatus) *admissionChecks {
	t.Helper()

	validator := mocks.NewHealthValidatorMock()
	validator.On("Validate", mock.Anything).Return(health)
	healthProcessor := event_processors.NewGenericHealthEventProcessor(
		context.Background(), "id", testUpstreamOptions(),
		validations.NewHealthValidationProcessor([]validations.Validator[protocol.AvailabilityStatus]{validator}),
	)
	require.NotNil(t, healthProcessor)

	labelsProcessor := mocks.NewLabelsProcessorMock()
	labelsProcessor.On("DetectOnce", mock.Anything).Return([]lo.Tuple2[string, string]{lo.T2("client_type", "geth")})
	labelsProcessor.On("Start").Return()
	labelsProcessor.On("Subscribe", "id_labels").Return()
	labelsProcessor.On("Stop").Return()

	methodsProcessor := mocks.NewMethodsProcessorMock()
	methodsProcessor.On("DetectOnce", mock.Anything).Return(mapset.NewThreadUnsafeSet("eth_call"), true)
	methodsProcessor.On("Start").Return()
	methodsProcessor.On("Subscribe", "id_methods").Return()
	methodsProcessor.On("Stop").Return()

	return &admissionChecks{
		aggregator: event_processors.NewUpstreamProcessorAggregator([]event_processors.UpstreamStateEventProcessor{
			healthProcessor,
			event_processors.NewLabelsEventProcessor(context.Background(), "id", labelsProcessor),
			event_processors.NewMethodsEventProcessor(context.Background(), "id", methodsProcessor),
		}),
		labelsProcessor:  labelsProcessor,
		methodsProcessor: methodsProcessor,
	}
}

// newAdmissionTestUpstream builds an upstream whose initial state has the config label
// region=eu and the given status.
func newAdmissionTestUpstream(
	t *testing.T,
	aggregator *event_processors.UpstreamProcessorAggregator,
	status protocol.AvailabilityStatus,
) (*upstreams.GenericUpstream, func(protocol.AbstractUpstreamStateEvent), *utils.Subscription[protocol.UpstreamEvent]) {
	t.Helper()
	loadMethodSpecs(t)

	upConfig := newUpstreamConfig(nil)
	initialState := protocol.DefaultUpstreamState(
		mustNewUpstreamMethods(t, upConfig.Methods), mapset.NewThreadUnsafeSet[protocol.Cap](), "00012", nil, nil,
	)
	initialState.Status = status
	initialState.Labels.AddLabel("region", "eu")

	upstream := upstreams.NewGenericUpstreamWithParams(upstreams.GenericUpstreamParams{
		Id:         "id",
		Chain:      chains.ETHEREUM,
		Config:     upConfig,
		Index:      "00012",
		State:      initialState,
		Processors: aggregator,
	})
	return upstream, upstream.Emit, upstream.Subscribe(t.Name())
}

func TestGenericUpstream_FirstEventCarriesTheAdmissionRound(t *testing.T) {
	checks := newAdmissionChecks(t, protocol.Available)
	upstream, _, sub := newAdmissionTestUpstream(t, checks.aggregator, protocol.Unavailable)
	t.Cleanup(upstream.Stop)

	upstream.Start()

	admitted, ok := nextUpstreamEvent(t, sub).EventType.(*protocol.ValidUpstreamEvent)
	require.True(t, ok, "nothing is published before the admission")
	assert.Equal(t, protocol.Available, admitted.State.Status)
	clientType, ok := admitted.State.Labels.GetLabel("client_type")
	assert.True(t, ok)
	assert.Equal(t, "geth", clientType)
	region, ok := admitted.State.Labels.GetLabel("region")
	assert.True(t, ok)
	assert.Equal(t, "eu", region)
	assert.False(t, admitted.State.UpstreamMethods.HasMethod("eth_call"))
	assert.True(t, admitted.State.UpstreamMethods.HasMethod("eth_getLogs"))
}

func TestGenericUpstream_AFailedHealthCheckIsPublishedAsUnavailable(t *testing.T) {
	checks := newAdmissionChecks(t, protocol.Unavailable)
	upstream, _, sub := newAdmissionTestUpstream(t, checks.aggregator, protocol.Unavailable)
	t.Cleanup(upstream.Stop)

	upstream.Start()

	admitted, ok := nextUpstreamEvent(t, sub).EventType.(*protocol.ValidUpstreamEvent)
	require.True(t, ok, "a failed check does not hold the upstream back")
	assert.Equal(t, protocol.Unavailable, admitted.State.Status)
}

func TestGenericUpstream_ReturnRunsTheAdmissionRoundAgain(t *testing.T) {
	checks := newAdmissionChecks(t, protocol.Available)
	upstream, emit, sub := newAdmissionTestUpstream(t, checks.aggregator, protocol.Unavailable)
	t.Cleanup(upstream.Stop)
	startUpstream(t, upstream, sub)
	checks.labelsProcessor.AssertNumberOfCalls(t, "DetectOnce", 1)

	emit(&protocol.FatalErrorUpstreamStateEvent{})
	require.IsType(t, &protocol.RemoveUpstreamEvent{}, nextUpstreamEvent(t, sub).EventType)
	emit(&protocol.ValidUpstreamStateEvent{})

	returned, ok := nextUpstreamEvent(t, sub).EventType.(*protocol.ValidUpstreamEvent)
	require.True(t, ok)
	assert.Equal(t, protocol.Available, returned.State.Status)
	assert.False(t, returned.State.UpstreamMethods.HasMethod("eth_call"))
	checks.labelsProcessor.AssertNumberOfCalls(t, "DetectOnce", 2)
	checks.methodsProcessor.AssertNumberOfCalls(t, "DetectOnce", 2)
}

// With every check disabled there is nothing to wait for and nothing that could ever move
// the upstream out of Unavailable, so it starts Available and is admitted at once.
func TestGenericUpstream_WithoutChecksIsAdmittedAtOnce(t *testing.T) {
	upstream, _, sub := newAdmissionTestUpstream(t, nil, protocol.Available)
	t.Cleanup(upstream.Stop)

	upstream.Start()

	admitted, ok := nextUpstreamEvent(t, sub).EventType.(*protocol.ValidUpstreamEvent)
	require.True(t, ok)
	assert.Equal(t, protocol.Available, admitted.State.Status)
}

func TestGenericUpstream_BareUpstreamStartsAndStops(t *testing.T) {
	upstream := upstreams.NewGenericUpstreamWithParams(upstreams.GenericUpstreamParams{Id: "bare", Chain: chains.ETHEREUM})
	sub := upstream.Subscribe(t.Name())

	upstream.Start()
	assert.IsType(t, &protocol.ValidUpstreamEvent{}, nextUpstreamEvent(t, sub).EventType)
	upstream.Stop()

	assert.False(t, upstream.Running())
}

func TestGenericUpstreamStop_StopsEveryProcessor(t *testing.T) {
	headProcessor := newHeadProcessorStub()
	aggregator := event_processors.NewUpstreamProcessorAggregator([]event_processors.UpstreamStateEventProcessor{headProcessor})
	upstream, _, sub := newTestGenericUpstream(t, nil, nil, aggregator)
	startUpstream(t, upstream, sub)
	require.True(t, headProcessor.Running())

	upstream.Stop()

	assert.False(t, headProcessor.Running())
}

// A live correction from a failed request must not override a configured bound.
func TestGenericUpstream_UpdateLowerBoundSkipsConfiguredTypes(t *testing.T) {
	conf := &config.Upstream{LowerBounds: config.UpstreamLowerBounds{"state": {Type: config.FixedLowerBound, Value: 100}}}
	upstream := upstreams.NewGenericUpstreamWithParams(upstreams.GenericUpstreamParams{
		Id: "manual", Chain: chains.ETHEREUM, Config: conf,
		State: protocol.UpstreamState{LowerBoundsInfo: protocol.NewLowerBoundInfo()},
	})
	sub := upstream.Subscribe(t.Name())
	upstream.Start()
	t.Cleanup(upstream.Stop)
	_ = nextUpstreamEvent(t, sub)

	upstream.UpdateLowerBound(protocol.NewLowerBoundDataNow(500, protocol.StateBound))
	upstream.UpdateLowerBound(protocol.NewLowerBoundDataNow(500, protocol.BlockBound))

	assert.Eventually(t, func() bool {
		_, ok := upstream.GetUpstreamState().LowerBoundsInfo.GetLowerBound(protocol.BlockBound)
		return ok
	}, time.Second, 10*time.Millisecond)
	_, ok := upstream.GetUpstreamState().LowerBoundsInfo.GetLowerBound(protocol.StateBound)
	assert.False(t, ok, "a configured state bound ignores live corrections")
}

func TestGenericUpstream_UpdateLowerBoundGoesThroughLowerBoundProcessor(t *testing.T) {
	lowerBoundProcessor := mocks.NewLowerBoundProcessorMock()
	eventProcessor := event_processors.NewGenericLowerBoundEventProcessor(context.Background(), "live", lowerBoundProcessor)
	data := protocol.NewLowerBoundDataNow(500, protocol.StateBound)
	lowerBoundProcessor.On("UpdateLiveBound", data).Return()
	upstream := upstreams.NewGenericUpstreamWithParams(upstreams.GenericUpstreamParams{
		Id: "live", Chain: chains.ETHEREUM, Config: &config.Upstream{},
		State:      protocol.UpstreamState{LowerBoundsInfo: protocol.NewLowerBoundInfo()},
		Processors: event_processors.NewUpstreamProcessorAggregator([]event_processors.UpstreamStateEventProcessor{eventProcessor}),
	})

	upstream.UpdateLowerBound(data)

	lowerBoundProcessor.AssertExpectations(t)
	_, ok := upstream.GetUpstreamState().LowerBoundsInfo.GetLowerBound(protocol.StateBound)
	assert.False(t, ok, "the processor publishes it, not the request path")
}
