package flow

import (
	"context"
	"testing"
	"time"

	mapset "github.com/deckarep/golang-set/v2"
	"github.com/drpcorg/nodecore/internal/config"
	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/quorum"
	"github.com/drpcorg/nodecore/internal/rating"
	"github.com/drpcorg/nodecore/internal/upstreams"
	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/nodecore/pkg/test_utils"
	"github.com/drpcorg/nodecore/pkg/test_utils/mocks"
	"github.com/drpcorg/nodecore/pkg/test_utils/specs_utils"
	"github.com/stretchr/testify/assert"
)

func newStrategyExec(t *testing.T, upstreamConfig *config.UpstreamConfig) *GenericExecutionFlow {
	t.Helper()
	specs_utils.LoadMethodSpecs()

	chSup := test_utils.CreateChainSupervisor()
	upSupervisor := mocks.NewUpstreamSupervisorMock()
	upSupervisor.On("GetChainSupervisor", chains.ETHEREUM).Return(chSup)

	registry := rating.NewRatingRegistry(upSupervisor, nil, &config.ScorePolicyConfig{
		CalculationFunctionName: config.DefaultLatencyPolicyFuncName,
		CalculationInterval:     1 * time.Minute,
	})

	return &GenericExecutionFlow{
		chain:              chains.ETHEREUM,
		upstreamSupervisor: upSupervisor,
		registry:           registry,
		appConfig:          &config.AppConfig{UpstreamConfig: upstreamConfig},
	}
}

func TestCreateStrategyDefaultsToRating(t *testing.T) {
	exec := newStrategyExec(t, &config.UpstreamConfig{})
	request := protocol.NewUpstreamJsonRpcRequest("1", protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: "eth_call"}, false, "eth")

	strategy := exec.createStrategy(context.Background(), request)

	assert.IsType(t, &RatingStrategy{}, strategy)
}

func TestCreateStrategyUsesBaseWhenConfigured(t *testing.T) {
	exec := newStrategyExec(t, &config.UpstreamConfig{BalancingStrategy: config.BaseBalancingStrategy})
	request := protocol.NewUpstreamJsonRpcRequest("1", protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: "eth_call"}, false, "eth")

	strategy := exec.createStrategy(context.Background(), request)

	assert.IsType(t, &GenericStrategy{}, strategy)
}

func TestCreateStrategyPerChainOverrideWinsOverGlobal(t *testing.T) {
	exec := newStrategyExec(t, &config.UpstreamConfig{
		BalancingStrategy: config.BaseBalancingStrategy,
		ChainDefaults: map[string]*config.ChainDefaults{
			chains.ETHEREUM.String(): {BalancingStrategy: config.RatingBalancingStrategy},
		},
	})
	request := protocol.NewUpstreamJsonRpcRequest("1", protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: "eth_call"}, false, "eth")

	strategy := exec.createStrategy(context.Background(), request)

	assert.IsType(t, &RatingStrategy{}, strategy)
}

// An API key's upstream restriction arrives as a group-label selector: every
// strategy must serve the request only from upstreams carrying one of the
// labels, for plain requests and subscriptions alike.
func TestCreateStrategyHonorsGroupLabelRestriction(t *testing.T) {
	specs_utils.LoadMethodSpecs()
	chSup := test_utils.CreateChainSupervisor()
	upSupervisor := mocks.NewUpstreamSupervisorMock()
	upSupervisor.On("GetChainSupervisor", chains.ETHEREUM).Return(chSup)
	for id, labels := range map[string][]string{"archive-up": {"archive"}, "full-up": {"full"}, "plain-up": nil} {
		test_utils.PublishEvent(chSup, id, protocol.Available, mapset.NewThreadUnsafeSet(protocol.WsCap))
		upSupervisor.On("GetUpstream", id).Return(
			upstreams.NewGenericUpstreamWithParams(upstreams.GenericUpstreamParams{
				Id:     id,
				Chain:  chains.ETHEREUM,
				Config: &config.Upstream{Id: id, GroupLabels: labels},
			}),
		)
	}
	registry := rating.NewRatingRegistry(upSupervisor, nil, &config.ScorePolicyConfig{
		CalculationFunctionName: config.DefaultLatencyPolicyFuncName,
		CalculationInterval:     1 * time.Minute,
	})
	exec := &GenericExecutionFlow{
		chain:              chains.ETHEREUM,
		upstreamSupervisor: upSupervisor,
		registry:           registry,
		appConfig:          &config.AppConfig{UpstreamConfig: &config.UpstreamConfig{BalancingStrategy: config.BaseBalancingStrategy}},
	}
	restriction := protocol.RequestGroupLabelSelector{Labels: []string{"archive"}}

	// createStrategy branches on IsSubscribe only, so the subscription case
	// reuses the one method the published upstream state supports.
	for name, isSub := range map[string]bool{"request": false, "subscription": true} {
		request := protocol.NewUpstreamJsonRpcRequest("1", protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: "eth_getBalance"}, isSub, "eth", restriction)
		t.Run(name, func(t *testing.T) {
			// A fresh strategy per attempt: base balancing round-robins, so
			// repeated picks would reach every upstream without the restriction.
			for range 5 {
				upstreamId, err := exec.createStrategy(context.Background(), request).SelectUpstream(request)
				assert.NoError(t, err)
				assert.Equal(t, "archive-up", upstreamId)
			}
			// Once the only admitted upstream is used, the request has nowhere
			// else to go - it is never retried on an excluded upstream.
			strategy := exec.createStrategy(context.Background(), request)
			_, err := strategy.SelectUpstream(request)
			assert.NoError(t, err)
			_, err = strategy.SelectUpstream(request)
			assert.Error(t, err)
		})
	}
}

// newLabelBalancedExec builds a flow for a chain under label-balancing that a
// request can only escape by skipping it: only "full" is in the order, the
// default group is off and a retry jumps to the next group.
func newLabelBalancedExec(t *testing.T, balancingStrategy config.BalancingStrategy) *GenericExecutionFlow {
	t.Helper()
	specs_utils.LoadMethodSpecs()

	chSup := test_utils.CreateChainSupervisor()
	upSupervisor := mocks.NewUpstreamSupervisorMock()
	upSupervisor.On("GetChainSupervisor", chains.ETHEREUM).Return(chSup)
	for id, labels := range map[string][]string{"full-up": {"full"}, "archive-up": {"archive"}, "plain-up": nil} {
		test_utils.PublishEvent(chSup, id, protocol.Available, mapset.NewThreadUnsafeSet(protocol.WsCap))
		upSupervisor.On("GetUpstream", id).Return(
			upstreams.NewGenericUpstreamWithParams(upstreams.GenericUpstreamParams{
				Id:     id,
				Chain:  chains.ETHEREUM,
				Config: &config.Upstream{Id: id, GroupLabels: labels},
			}),
		)
	}
	registry := rating.NewRatingRegistry(upSupervisor, nil, &config.ScorePolicyConfig{
		CalculationFunctionName: config.DefaultLatencyPolicyFuncName,
		CalculationInterval:     1 * time.Minute,
	})

	return &GenericExecutionFlow{
		chain:              chains.ETHEREUM,
		upstreamSupervisor: upSupervisor,
		registry:           registry,
		appConfig: &config.AppConfig{UpstreamConfig: &config.UpstreamConfig{
			BalancingStrategy: balancingStrategy,
			LabelBalancing: &config.LabelBalancingConfig{
				Order:          []string{"full"},
				PassOnError:    true,
				IncludeDefault: new(false),
			},
		}},
	}
}

func routedRequest(isSub bool, selectors ...protocol.RequestSelector) protocol.RequestHolder {
	return protocol.NewUpstreamJsonRpcRequest("1", protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: "eth_getBalance"}, isSub, "eth", selectors...)
}

// withOverrides puts config overrides on a request, the way a caller does
// before the request enters the flow.
func withOverrides(request protocol.RequestHolder, overrides protocol.ConfigOverrides) protocol.RequestHolder {
	request.RequestOptions().SetConfigOverrides(overrides)
	return request
}

func upstreamIdSelector(values ...string) protocol.RequestUpstreamIdSelector {
	return protocol.RequestUpstreamIdSelector{Ids: mapset.NewThreadUnsafeSet(values...)}
}

var headerArchive = protocol.RequestGroupLabelSelector{Labels: []string{"archive"}, FromRoutingHeader: true}

// plain-up carries no order label and include-default is off: label-balancing
// would never reach it, the id header must
func TestCreateStrategyUpstreamIdSkipsLabelBalancing(t *testing.T) {
	exec := newLabelBalancedExec(t, "")
	request := routedRequest(false, upstreamIdSelector("plain-up"))

	strategy := exec.createStrategy(context.Background(), request)

	assert.IsType(t, &RatingStrategy{}, strategy)
	upstreamId, err := strategy.SelectUpstream(request)
	assert.NoError(t, err)
	assert.Equal(t, "plain-up", upstreamId)
	_, err = strategy.SelectUpstream(request) // a retry has nowhere else to go
	assert.Error(t, err)
}

// upstreamSelector names an upstream by the key test_utils.PublishEvent gives it
func upstreamSelector(id string) protocol.RequestUpstreamSelector {
	return protocol.RequestUpstreamSelector{UpstreamKey: test_utils.UpstreamKey(id)}
}

// plain-up is outside the label order and the default group is off: only a
// request that skips label-balancing reaches it
func TestCreateStrategyUpstreamSelectorSkipsLabelBalancing(t *testing.T) {
	exec := newLabelBalancedExec(t, "")
	request := routedRequest(false, upstreamSelector("plain-up"))

	strategy := exec.createStrategy(context.Background(), request)

	assert.IsType(t, &RatingStrategy{}, strategy)
	upstreamId, err := strategy.SelectUpstream(request)
	assert.NoError(t, err)
	assert.Equal(t, "plain-up", upstreamId)
	_, err = strategy.SelectUpstream(request) // a retry has nowhere else to go
	assert.Error(t, err)
}

func TestCreateStrategyUpstreamSelectorUnderAndSkipsLabelBalancing(t *testing.T) {
	exec := newLabelBalancedExec(t, "")
	request := routedRequest(false, protocol.RequestAndSelector{Children: []protocol.RequestSelector{
		protocol.RequestAndSelector{Children: []protocol.RequestSelector{upstreamSelector("plain-up")}},
	}})

	strategy := exec.createStrategy(context.Background(), request)

	assert.IsType(t, &RatingStrategy{}, strategy)
	upstreamId, err := strategy.SelectUpstream(request)
	assert.NoError(t, err)
	assert.Equal(t, "plain-up", upstreamId)
	_, err = strategy.SelectUpstream(request)
	assert.Error(t, err)
}

// under OR the selector no longer names one upstream, so the request stays
// under label-balancing
func TestCreateStrategyUpstreamSelectorUnderOrKeepsLabelBalancing(t *testing.T) {
	exec := newLabelBalancedExec(t, "")
	request := routedRequest(false, protocol.RequestOrSelector{Children: []protocol.RequestSelector{
		upstreamSelector("plain-up"),
		upstreamSelector("full-up"),
	}})

	assert.IsType(t, &LabelGroupStrategy{}, exec.createStrategy(context.Background(), request))
}

// a key no upstream has - the upstream points somewhere else now - matches
// nothing, and nothing else is tried
func TestCreateStrategyUpstreamSelectorUnknownKeyHasNoUpstream(t *testing.T) {
	exec := newLabelBalancedExec(t, "")
	request := routedRequest(false, protocol.RequestUpstreamSelector{UpstreamKey: "plain-up-000000000000"})

	_, err := exec.createStrategy(context.Background(), request).SelectUpstream(request)

	assert.Error(t, err)
}

func TestCreateStrategyUpstreamIdUsesBaseWhenConfigured(t *testing.T) {
	exec := newLabelBalancedExec(t, config.BaseBalancingStrategy)
	request := routedRequest(false, upstreamIdSelector("archive-up", "plain-up"))

	strategy := exec.createStrategy(context.Background(), request)

	assert.IsType(t, &GenericStrategy{}, strategy)
	first, err := strategy.SelectUpstream(request)
	assert.NoError(t, err)
	second, err := strategy.SelectUpstream(request)
	assert.NoError(t, err)
	assert.ElementsMatch(t, []string{"archive-up", "plain-up"}, []string{first, second})
	_, err = strategy.SelectUpstream(request)
	assert.Error(t, err)
}

// pass-on-error and a label outside `order` must not get in the header's way
func TestCreateStrategyGroupHeaderSkipsLabelBalancing(t *testing.T) {
	exec := newLabelBalancedExec(t, "")
	request := routedRequest(false, headerArchive)

	strategy := exec.createStrategy(context.Background(), request)

	assert.IsType(t, &RatingStrategy{}, strategy)
	upstreamId, err := strategy.SelectUpstream(request)
	assert.NoError(t, err)
	assert.Equal(t, "archive-up", upstreamId)
}

// an API key's restriction alone is still routed by label-balancing
func TestCreateStrategyKeyGroupRestrictionKeepsLabelBalancing(t *testing.T) {
	exec := newLabelBalancedExec(t, "")
	request := routedRequest(false, protocol.RequestGroupLabelSelector{Labels: []string{"archive"}})

	assert.IsType(t, &LabelGroupStrategy{}, exec.createStrategy(context.Background(), request))
}

func TestCreateStrategyRoutingSelectorsCombine(t *testing.T) {
	exec := newLabelBalancedExec(t, "")
	keyFull := protocol.RequestGroupLabelSelector{Labels: []string{"full"}}
	tests := []struct {
		name      string
		selectors []protocol.RequestSelector
		expected  string // "" = no upstream
	}{
		{"group header and matching id", []protocol.RequestSelector{headerArchive, upstreamIdSelector("archive-up")}, "archive-up"},
		{"group header and id outside the group", []protocol.RequestSelector{headerArchive, upstreamIdSelector("plain-up")}, ""},
		{"key restriction and id inside it", []protocol.RequestSelector{keyFull, upstreamIdSelector("full-up")}, "full-up"},
		{"key restriction and id outside it", []protocol.RequestSelector{keyFull, upstreamIdSelector("plain-up")}, ""},
		{"unknown id", []protocol.RequestSelector{upstreamIdSelector("no-such-upstream")}, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(te *testing.T) {
			request := routedRequest(false, test.selectors...)
			upstreamId, err := exec.createStrategy(context.Background(), request).SelectUpstream(request)
			if test.expected == "" {
				assert.Error(te, err)
				return
			}
			assert.NoError(te, err)
			assert.Equal(te, test.expected, upstreamId)
		})
	}
}

// the branches ahead of the label-balancing check keep their place
func TestCreateStrategyRoutingSelectorsLeaveEarlierBranchesAlone(t *testing.T) {
	exec := newLabelBalancedExec(t, "")

	subscription := routedRequest(true, upstreamIdSelector("plain-up"))
	subStrategy := exec.createStrategy(context.Background(), subscription)
	assert.IsType(t, &GenericStrategy{}, subStrategy)
	upstreamId, err := subStrategy.SelectUpstream(subscription)
	assert.NoError(t, err)
	assert.Equal(t, "plain-up", upstreamId)

	// no drpc upstream on the chain: quorum must still answer for itself
	quorumCtx := quorum.WithParams(context.Background(), quorum.Params{Quorum: 1, QuorumOf: 1})
	assert.IsType(t, &FailingStrategy{}, exec.createStrategy(quorumCtx, routedRequest(false, upstreamIdSelector("plain-up"))))
}

// label-balancing off for the request: the configured strategy takes over
func TestCreateStrategySkipLabelBalancingUsesConfiguredStrategy(t *testing.T) {
	skip := protocol.ConfigOverrides{SkipLabelBalancing: true}

	ratingExec := newLabelBalancedExec(t, "")
	assert.IsType(t, &RatingStrategy{}, ratingExec.createStrategy(context.Background(), withOverrides(routedRequest(false), skip)))

	baseExec := newLabelBalancedExec(t, config.BaseBalancingStrategy)
	assert.IsType(t, &GenericStrategy{}, baseExec.createStrategy(context.Background(), withOverrides(routedRequest(false), skip)))
}

// include-default is off and only "full" is ordered: without label-balancing
// every upstream of the chain is a candidate
func TestCreateStrategySkipLabelBalancingReachesEveryUpstream(t *testing.T) {
	exec := newLabelBalancedExec(t, config.BaseBalancingStrategy)
	request := withOverrides(routedRequest(false), protocol.ConfigOverrides{SkipLabelBalancing: true})
	strategy := exec.createStrategy(context.Background(), request)

	picked := mapset.NewThreadUnsafeSet[string]()
	for range 3 {
		upstreamId, err := strategy.SelectUpstream(request)
		assert.NoError(t, err)
		picked.Add(upstreamId)
	}
	assert.True(t, picked.Equal(mapset.NewThreadUnsafeSet("full-up", "archive-up", "plain-up")), "picked %v", picked)
}

// the config's precedence holds: a strategy override does not lift label-balancing
func TestCreateStrategyStrategyOverrideAloneKeepsLabelBalancing(t *testing.T) {
	exec := newLabelBalancedExec(t, "")
	request := withOverrides(routedRequest(false), protocol.ConfigOverrides{BalancingStrategy: config.BaseBalancingStrategy})

	assert.IsType(t, &LabelGroupStrategy{}, exec.createStrategy(context.Background(), request))
}

func TestCreateStrategyBalancingStrategyOverride(t *testing.T) {
	onRating := newStrategyExec(t, &config.UpstreamConfig{})
	baseRequest := withOverrides(routedRequest(false), protocol.ConfigOverrides{BalancingStrategy: config.BaseBalancingStrategy})
	assert.IsType(t, &GenericStrategy{}, onRating.createStrategy(context.Background(), baseRequest))

	// the override also beats a per-chain value
	onBase := newStrategyExec(t, &config.UpstreamConfig{
		BalancingStrategy: config.BaseBalancingStrategy,
		ChainDefaults:     map[string]*config.ChainDefaults{chains.ETHEREUM.String(): {BalancingStrategy: config.BaseBalancingStrategy}},
	})
	ratingRequest := withOverrides(routedRequest(false), protocol.ConfigOverrides{BalancingStrategy: config.RatingBalancingStrategy})
	assert.IsType(t, &RatingStrategy{}, onBase.createStrategy(context.Background(), ratingRequest))
}

func TestCreateStrategySkipLabelBalancingAndStrategyTogether(t *testing.T) {
	exec := newLabelBalancedExec(t, "")
	request := withOverrides(routedRequest(false), protocol.ConfigOverrides{SkipLabelBalancing: true, BalancingStrategy: config.BaseBalancingStrategy})

	assert.IsType(t, &GenericStrategy{}, exec.createStrategy(context.Background(), request))
}

// nothing to skip, nothing changes
func TestCreateStrategySkipLabelBalancingWithoutLabelBalancingConfig(t *testing.T) {
	exec := newStrategyExec(t, &config.UpstreamConfig{BalancingStrategy: config.BaseBalancingStrategy})
	request := withOverrides(routedRequest(false), protocol.ConfigOverrides{SkipLabelBalancing: true})

	assert.IsType(t, &GenericStrategy{}, exec.createStrategy(context.Background(), request))
}

// the branches ahead of the label-balancing check keep their place
func TestCreateStrategyConfigOverridesLeaveEarlierBranchesAlone(t *testing.T) {
	exec := newLabelBalancedExec(t, "")
	overrides := protocol.ConfigOverrides{SkipLabelBalancing: true, BalancingStrategy: config.RatingBalancingStrategy}

	assert.IsType(t, &GenericStrategy{}, exec.createStrategy(context.Background(), withOverrides(routedRequest(true), overrides)))

	quorumCtx := quorum.WithParams(context.Background(), quorum.Params{Quorum: 1, QuorumOf: 1})
	assert.IsType(t, &FailingStrategy{}, exec.createStrategy(quorumCtx, withOverrides(routedRequest(false), overrides)))

	// a sticky send stays bound to the upstream that created the filter
	stickySend := withOverrides(
		protocol.NewUpstreamJsonRpcRequest("1", protocol.JsonRpcRequestBody{Id: []byte(`1`), Method: "eth_getFilterChanges", Params: []byte(`["0x1234567890abcdef"]`)}, false, "eth"),
		overrides,
	)
	stickyStrategy, ok := exec.createStrategy(context.Background(), stickySend).(*RatingStrategy)
	if assert.True(t, ok) && assert.Len(t, stickyStrategy.additionalMatchers, 1) {
		assert.IsType(t, &UpstreamIndexMatcher{}, stickyStrategy.additionalMatchers[0])
	}
}

// the fresher head sits outside the first group: only a request that skips
// label-balancing is ordered by head across the whole chain
func TestCreateStrategySkipLabelBalancingOrdersAllUpstreamsByHead(t *testing.T) {
	latest := protocol.RequestBlockTagSelector{Tag: protocol.BlockTagLatest}
	request := routedRequest(false, latest)

	grouped := newLabelBalancedExec(t, "")
	publishStateWithBlocks(grouped.upstreamSupervisor.GetChainSupervisor(chains.ETHEREUM), "archive-up", 200, 0, 0)
	upstreamId, err := grouped.createStrategy(context.Background(), request).SelectUpstream(request)
	assert.NoError(t, err)
	assert.Equal(t, "full-up", upstreamId)

	skipped := newLabelBalancedExec(t, "")
	skippingRequest := withOverrides(routedRequest(false, latest), protocol.ConfigOverrides{SkipLabelBalancing: true})
	publishStateWithBlocks(skipped.upstreamSupervisor.GetChainSupervisor(chains.ETHEREUM), "archive-up", 200, 0, 0)
	upstreamId, err = skipped.createStrategy(context.Background(), skippingRequest).SelectUpstream(skippingRequest)
	assert.NoError(t, err)
	assert.Equal(t, "archive-up", upstreamId)
}
