package upstreams

import (
	"context"
	"testing"
	"time"

	mapset "github.com/deckarep/golang-set/v2"
	"github.com/drpcorg/nodecore/internal/config"
	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams/event_processors"
	"github.com/drpcorg/nodecore/internal/upstreams/methods"
	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/nodecore/pkg/test_utils/specs_utils"
	"github.com/drpcorg/nodecore/pkg/utils"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type roundCheck func(ctx context.Context) []protocol.AbstractUpstreamStateEvent

// testAdmissionState is an initial state with the method set of the eth spec, so a test can
// ask whether a method is there.
func testAdmissionState(t *testing.T) protocol.UpstreamState {
	t.Helper()
	specs_utils.LoadMethodSpecs()

	upstreamMethods, err := methods.NewUpstreamMethods("eth", &config.MethodsConfig{}, nil)
	require.NoError(t, err)
	return protocol.DefaultUpstreamState(upstreamMethods, mapset.NewThreadUnsafeSet[protocol.Cap](), "00012", nil, nil)
}

func startAdmissionPipeline(
	t *testing.T,
	aggregator *event_processors.UpstreamProcessorAggregator,
	reducer *upstreamStateReducer,
	pauseHead bool,
	admissionRound bool,
) (*upstreamStatePipeline, *utils.Subscription[protocol.UpstreamEvent]) {
	t.Helper()
	pipeline := newUpstreamStatePipeline(
		"id", chains.ETHEREUM, testAdmissionState(t), reducer, aggregator, newProcessorRequirements(pauseHead), admissionRound,
	)
	sub := pipeline.subscribe(t.Name())

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go pipeline.run(ctx)

	return pipeline, sub
}

// blockingCheck is a check that reports it was entered and then waits to be released.
func blockingCheck(results ...protocol.AbstractUpstreamStateEvent) (check roundCheck, entered <-chan struct{}, release chan<- struct{}) {
	enteredChan := make(chan struct{}, 10)
	releaseChan := make(chan struct{})
	return func(context.Context) []protocol.AbstractUpstreamStateEvent {
		enteredChan <- struct{}{}
		<-releaseChan
		return results
	}, enteredChan, releaseChan
}

func waitEntered(t *testing.T, entered <-chan struct{}) {
	t.Helper()

	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for the admission round to start")
	}
}

func validState(t *testing.T, event protocol.UpstreamEvent) protocol.UpstreamState {
	t.Helper()

	validEvent, ok := event.EventType.(*protocol.ValidUpstreamEvent)
	require.True(t, ok, "expected a ValidUpstreamEvent, got %T", event.EventType)
	return *validEvent.State
}

func TestPipelineResetsTheStateAtAdmission(t *testing.T) {
	aggregator, _ := newStubAggregator()
	pipeline, sub := startAdmissionPipeline(t, aggregator, newTestReducer(t), true, false)

	pipeline.emit(&protocol.StatusUpstreamStateEvent{Status: protocol.Unavailable})
	require.Eventually(t, func() bool {
		return pipeline.state().Status == protocol.Unavailable
	}, time.Second, 5*time.Millisecond, "the state is stored while the upstream is out")
	noEvent(t, sub)

	pipeline.emit(&protocol.ValidUpstreamStateEvent{})

	assert.Equal(t, protocol.Available, validState(t, nextEvent(t, sub)).Status)
}

func TestPipelineForgetsTheRulesOnReturn(t *testing.T) {
	aggregator, _ := newStubAggregator()
	pipeline, sub := startAdmissionPipeline(t, aggregator, newTestReducer(t), true, false)
	pipeline.emit(&protocol.ValidUpstreamStateEvent{})
	nextEvent(t, sub)

	pipeline.emit(&protocol.BanMethodUpstreamStateEvent{Method: "eth_call"})
	banned, ok := nextEvent(t, sub).EventType.(*protocol.StateUpstreamEvent)
	require.True(t, ok)
	require.False(t, banned.State.UpstreamMethods.HasMethod("eth_call"))
	pipeline.emit(&protocol.HeadLagUpstreamStateEvent{Lag: 10})
	lagging, ok := nextEvent(t, sub).EventType.(*protocol.StateUpstreamEvent)
	require.True(t, ok)
	require.Equal(t, protocol.Syncing, lagging.State.Status)

	pipeline.emit(&protocol.FatalErrorUpstreamStateEvent{})
	require.IsType(t, &protocol.RemoveUpstreamEvent{}, nextEvent(t, sub).EventType)
	pipeline.emit(&protocol.ValidUpstreamStateEvent{})

	returned := validState(t, nextEvent(t, sub))
	assert.Equal(t, protocol.Available, returned.Status)
	assert.True(t, returned.UpstreamMethods.HasMethod("eth_call"))
}

// The settings validator reports Valid on every tick. Only a Valid that admits may reset.
func TestPipelineKeepsTheStateOnAValidWhileAdmitted(t *testing.T) {
	aggregator, stubs, round := newRoundAggregator(nil)
	pipeline, sub := startAdmissionPipeline(t, aggregator, newTestReducer(t), true, true)
	pipeline.emit(&protocol.ValidUpstreamStateEvent{})
	nextEvent(t, sub)
	pipeline.emit(&protocol.StatusUpstreamStateEvent{Status: protocol.Unavailable})
	nextEvent(t, sub)

	pipeline.emit(&protocol.ValidUpstreamStateEvent{})

	noEvent(t, sub)
	assert.Equal(t, protocol.Unavailable, pipeline.state().Status)
	assert.Equal(t, int32(1), round.calls.Load())
	for processorType, stub := range stubs {
		assert.Equal(t, int32(1), stub.resets.Load(), "processor %d", processorType)
	}
}

func TestPipelineResetsItsProcessorsOncePerAdmission(t *testing.T) {
	aggregator, stubs := newStubAggregator()
	pipeline, sub := startAdmissionPipeline(t, aggregator, newTestReducer(t), true, false)
	lowerBounds := stubs[event_processors.LowerBoundEventProcessorType]

	pipeline.emit(&protocol.ValidUpstreamStateEvent{})
	nextEvent(t, sub)
	assert.Equal(t, int32(1), lowerBounds.resets.Load())

	pipeline.emit(&protocol.FatalErrorUpstreamStateEvent{})
	nextEvent(t, sub)
	assert.Equal(t, int32(1), lowerBounds.resets.Load(), "a removal resets nothing")

	pipeline.emit(&protocol.ValidUpstreamStateEvent{})
	nextEvent(t, sub)
	assert.Equal(t, int32(2), lowerBounds.resets.Load())
}

func TestPipelineWithoutTheRoundRunsNoCheck(t *testing.T) {
	aggregator, _, round := newRoundAggregator(nil)
	pipeline, sub := startAdmissionPipeline(t, aggregator, newTestReducer(t), true, false)

	pipeline.emit(&protocol.ValidUpstreamStateEvent{})

	validState(t, nextEvent(t, sub))
	assert.Equal(t, int32(0), round.calls.Load())
}

func TestPipelineRoundResultsAreInTheFirstEvent(t *testing.T) {
	var resetsSeenByTheCheck int32
	var lowerBounds *processorStub
	aggregator, stubs, _ := newRoundAggregator(func(context.Context) []protocol.AbstractUpstreamStateEvent {
		resetsSeenByTheCheck = lowerBounds.resets.Load()
		return []protocol.AbstractUpstreamStateEvent{
			&protocol.StatusUpstreamStateEvent{Status: protocol.Immature},
			&protocol.LabelsUpstreamStateEvent{Labels: lo.T2("client_type", "geth")},
			&protocol.UnsupportedMethodsUpstreamStateEvent{Methods: mapset.NewThreadUnsafeSet("eth_call")},
		}
	})
	lowerBounds = stubs[event_processors.LowerBoundEventProcessorType]
	pipeline, sub := startAdmissionPipeline(t, aggregator, newTestReducer(t), true, true)

	pipeline.emit(&protocol.ValidUpstreamStateEvent{})

	admitted := validState(t, nextEvent(t, sub))
	assert.Equal(t, protocol.Immature, admitted.Status)
	clientType, ok := admitted.Labels.GetLabel("client_type")
	assert.True(t, ok)
	assert.Equal(t, "geth", clientType)
	assert.False(t, admitted.UpstreamMethods.HasMethod("eth_call"))
	assert.True(t, admitted.UpstreamMethods.HasMethod("eth_getLogs"))
	assert.Equal(t, int32(1), resetsSeenByTheCheck, "the reset comes before the round")
	noEvent(t, sub)
}

func TestPipelineRunsOnlyTheSettingsValidatorDuringTheRound(t *testing.T) {
	check, entered, release := blockingCheck()
	aggregator, stubs, _ := newRoundAggregator(check)
	pipeline, sub := startAdmissionPipeline(t, aggregator, newTestReducer(t), true, true)

	pipeline.emit(&protocol.ValidUpstreamStateEvent{})
	waitEntered(t, entered)

	assert.Equal(t, []event_processors.EventProcessorType{event_processors.SettingsValidatorProcessorType}, runningProcessors(stubs))
	noEvent(t, sub)

	close(release)
	validState(t, nextEvent(t, sub))
	assert.Equal(t, allProcessors, runningProcessors(stubs))
}

// An event that arrives during the round is read after it: the upstream is admitted, then
// removed through the ordinary path.
func TestPipelineFatalDuringTheRoundRemovesAfterTheAdmission(t *testing.T) {
	check, entered, release := blockingCheck()
	aggregator, _, _ := newRoundAggregator(check)
	pipeline, sub := startAdmissionPipeline(t, aggregator, newTestReducer(t), true, true)

	pipeline.emit(&protocol.ValidUpstreamStateEvent{})
	waitEntered(t, entered)
	pipeline.emit(&protocol.FatalErrorUpstreamStateEvent{})
	close(release)

	validState(t, nextEvent(t, sub))
	assert.IsType(t, &protocol.RemoveUpstreamEvent{}, nextEvent(t, sub).EventType)
}

func TestPipelineRepeatedValidDuringTheRoundRunsOneRound(t *testing.T) {
	check, entered, release := blockingCheck()
	aggregator, _, round := newRoundAggregator(check)
	pipeline, sub := startAdmissionPipeline(t, aggregator, newTestReducer(t), true, true)

	pipeline.emit(&protocol.ValidUpstreamStateEvent{})
	waitEntered(t, entered)
	pipeline.emit(&protocol.ValidUpstreamStateEvent{})
	close(release)

	validState(t, nextEvent(t, sub))
	noEvent(t, sub)
	assert.Equal(t, int32(1), round.calls.Load())
}

// A check that never returns must not keep the upstream alive past its Stop.
func TestPipelineStopDuringTheRoundPublishesNothing(t *testing.T) {
	entered := make(chan struct{}, 1)
	aggregator, stubs, _ := newRoundAggregator(func(ctx context.Context) []protocol.AbstractUpstreamStateEvent {
		entered <- struct{}{}
		<-ctx.Done()
		return []protocol.AbstractUpstreamStateEvent{&protocol.StatusUpstreamStateEvent{Status: protocol.Unavailable}}
	})
	reducer := newTestReducer(t)
	pipeline := newUpstreamStatePipeline(
		"id", chains.ETHEREUM, testAdmissionState(t), reducer, aggregator, newProcessorRequirements(true), true,
	)
	sub := pipeline.subscribe(t.Name())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopped := make(chan struct{})
	go func() {
		pipeline.run(ctx)
		close(stopped)
	}()

	pipeline.emit(&protocol.ValidUpstreamStateEvent{})
	waitEntered(t, entered)
	cancel()

	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("the state loop did not end with its context")
	}
	noEvent(t, sub)
	assert.False(t, reducer.admitted)
	assert.Equal(t, protocol.Available, pipeline.state().Status, "the results of a cancelled round are dropped")
	assert.Equal(t, int32(0), stubs[event_processors.HeadEventProcessorType].starts.Load())
}

func TestPipelineRoundSyncingVerdictKeepsAPausedHeadOff(t *testing.T) {
	aggregator, stubs, _ := newRoundAggregator(func(context.Context) []protocol.AbstractUpstreamStateEvent {
		return []protocol.AbstractUpstreamStateEvent{&protocol.StatusUpstreamStateEvent{Status: protocol.Syncing}}
	})
	pipeline, sub := startAdmissionPipeline(t, aggregator, newTestReducer(t), true, true)

	pipeline.emit(&protocol.ValidUpstreamStateEvent{})

	assert.Equal(t, protocol.Syncing, validState(t, nextEvent(t, sub)).Status)
	head := stubs[event_processors.HeadEventProcessorType]
	assert.False(t, head.Running())
	assert.Equal(t, int32(0), head.starts.Load())
	assert.True(t, stubs[event_processors.BlockEventProcessorType].Running())
}

// An unban armed before a removal still fires after the return, when its ban is forgotten.
func TestPipelineOldUnbanAfterAReturnChangesNothing(t *testing.T) {
	specs_utils.LoadMethodSpecs()
	reducer := newUpstreamStateReducer(
		"id",
		newAvailabilityRule(protocol.Available, 6),
		newMethodsRule("id", "eth", &config.MethodsConfig{BanDuration: 20 * time.Millisecond}, nil),
	)
	aggregator, _ := newStubAggregator()
	pipeline, sub := startAdmissionPipeline(t, aggregator, reducer, true, false)
	pipeline.emit(&protocol.ValidUpstreamStateEvent{})
	nextEvent(t, sub)

	pipeline.emit(&protocol.BanMethodUpstreamStateEvent{Method: "eth_call"})
	require.IsType(t, &protocol.StateUpstreamEvent{}, nextEvent(t, sub).EventType)
	pipeline.emit(&protocol.FatalErrorUpstreamStateEvent{})
	require.IsType(t, &protocol.RemoveUpstreamEvent{}, nextEvent(t, sub).EventType)
	pipeline.emit(&protocol.ValidUpstreamStateEvent{})
	require.True(t, validState(t, nextEvent(t, sub)).UpstreamMethods.HasMethod("eth_call"))

	noEvent(t, sub)
	assert.True(t, pipeline.state().UpstreamMethods.HasMethod("eth_call"))
}

func TestStartingStatus(t *testing.T) {
	withHealth := event_processors.NewUpstreamProcessorAggregator([]event_processors.UpstreamStateEventProcessor{
		newProcessorStub(event_processors.HealthValidatorProcessorType),
	})
	withoutHealth := event_processors.NewUpstreamProcessorAggregator(nil)

	assert.Equal(t, protocol.Unavailable, startingStatus(true, withHealth))
	assert.Equal(t, protocol.Available, startingStatus(true, withoutHealth),
		"without a health validator nothing could ever move the upstream out of Unavailable")
	assert.Equal(t, protocol.Available, startingStatus(false, withHealth))
}

// newEthereumUpstreamForAdmission builds an upstream through the real constructor, the way
// the factory does.
func newEthereumUpstreamForAdmission(t *testing.T, admissionRound, disableHealthValidation bool) *GenericUpstream {
	t.Helper()
	specs_utils.LoadMethodSpecs()

	conf := &config.Upstream{
		Id:            "u1",
		ChainName:     "ethereum",
		HeadConnector: "json-rpc",
		PollInterval:  time.Second,
		Methods:       &config.MethodsConfig{BanDuration: time.Minute},
		Options: &chains.Options{
			InternalTimeout:             time.Second,
			ValidationInterval:          time.Second,
			DisableValidation:           new(false),
			DisableChainValidation:      new(true),
			DisableSettingsValidation:   new(true),
			DisableHealthValidation:     new(disableHealthValidation),
			DisableLowerBoundsDetection: new(true),
			DisableLabelsDetection:      new(true),
			DisableMethodsDetection:     new(true),
			ValidateSyncing:             new(true),
			ValidatePeers:               new(false),
			ValidateCallLimit:           new(false),
		},
	}
	configuredChain := chains.GetChain("ethereum")
	upstreamMethods, err := methods.NewUpstreamMethods(configuredChain.MethodSpec, conf.Methods, nil)
	require.NoError(t, err)

	stub := &typedStubConnector{}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	upstream, err := NewGenericUpstream(ctx, cancel, conf, configuredChain, 12, &upstreamCreationData{
		upstreamConnectorsInfo: &connectorsInfo{
			internalRequestConnector: stub,
			headConnector:            stub,
		},
		upstreamMethods: upstreamMethods,
		admissionRound:  admissionRound,
	})
	require.NoError(t, err)
	return upstream
}

func TestNewGenericUpstreamStartsUnavailableWithTheAdmissionRound(t *testing.T) {
	upstream := newEthereumUpstreamForAdmission(t, true, false)

	assert.Equal(t, protocol.Unavailable, upstream.GetUpstreamState().Status)
	assert.True(t, upstream.state.admissionRound)
}

func TestNewGenericUpstreamStartsAvailableWithoutAHealthValidator(t *testing.T) {
	upstream := newEthereumUpstreamForAdmission(t, true, true)

	assert.Equal(t, protocol.Available, upstream.GetUpstreamState().Status)
}

func TestNewGenericUpstreamStartsAvailableWithoutTheAdmissionRound(t *testing.T) {
	upstream := newEthereumUpstreamForAdmission(t, false, false)

	assert.Equal(t, protocol.Available, upstream.GetUpstreamState().Status)
	assert.False(t, upstream.state.admissionRound)
}
