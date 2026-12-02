package flow

import (
	"testing"

	mapset "github.com/deckarep/golang-set/v2"
	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/pkg/test_utils/mocks"
	"github.com/stretchr/testify/assert"
)

func TestMultiMatcher(t *testing.T) {
	method := NewMethodMatcher("eth_getBalance")
	status := NewStatusMatcher()
	multiMatcher := NewMultiMatcher(method, status)
	methods := mocks.NewMethodsMock()
	methods.On("HasMethod", "eth_getBalance").Return(true)
	state := protocol.UpstreamState{Status: protocol.Available, UpstreamMethods: methods}

	resp := multiMatcher.Match("1", &state)

	assert.Equal(t, SuccessResponse{}, resp)
	assert.Equal(t, SuccessType, resp.Type())
}

func TestMultiMatcherResponseMethodType(t *testing.T) {
	method := NewMethodMatcher("no-method")
	status := NewStatusMatcher()
	multiMatcher := NewMultiMatcher(method, status)
	methods := mocks.NewMethodsMock()
	methods.On("HasMethod", "no-method").Return(false)
	state := protocol.UpstreamState{Status: protocol.Unavailable, UpstreamMethods: methods}

	resp := multiMatcher.Match("1", &state)

	assert.IsType(t, MethodResponse{}, resp)
	assert.Equal(t, MethodType, resp.Type())
	assert.Equal(t, "method no-method is not supported", resp.Cause())
}

func TestMethodMatcher(t *testing.T) {
	matcher := NewMethodMatcher("eth_getBalance")
	methods := mocks.NewMethodsMock()
	methods.On("HasMethod", "eth_getBalance").Return(true)
	state := protocol.UpstreamState{UpstreamMethods: methods}

	resp := matcher.Match("1", &state)

	assert.Equal(t, SuccessResponse{}, resp)
	assert.Equal(t, SuccessType, resp.Type())
}

func TestMethodMatcherNoMethod(t *testing.T) {
	matcher := NewMethodMatcher("no-method")
	methods := mocks.NewMethodsMock()
	methods.On("HasMethod", "no-method").Return(false)
	state := protocol.UpstreamState{UpstreamMethods: methods}

	resp := matcher.Match("1", &state)

	assert.IsType(t, MethodResponse{}, resp)
	assert.Equal(t, MethodType, resp.Type())
	assert.Equal(t, "method no-method is not supported", resp.Cause())
}

func TestStatusMatcher(t *testing.T) {
	matcher := NewStatusMatcher()
	state := protocol.UpstreamState{Status: protocol.Available}

	resp := matcher.Match("1", &state)

	assert.Equal(t, SuccessResponse{}, resp)
	assert.Equal(t, SuccessType, resp.Type())
}

func TestStatusMatcherNotAvailable(t *testing.T) {
	matcher := NewStatusMatcher()
	state := protocol.UpstreamState{Status: protocol.Unavailable}

	resp := matcher.Match("1", &state)

	assert.Equal(t, AvailabilityResponse{}, resp)
	assert.Equal(t, "upstream is not available", resp.Cause())
	assert.Equal(t, AvailabilityType, resp.Type())
}

func TestCapMatcher(t *testing.T) {
	matcher := NewCapMatcher(protocol.WsCap, "sub")
	state := protocol.UpstreamState{Caps: mapset.NewThreadUnsafeSet[protocol.Cap](protocol.WsCap)}

	resp := matcher.Match("1", &state)

	assert.Equal(t, SuccessResponse{}, resp)
	assert.Equal(t, SuccessType, resp.Type())
}

func TestCapMatcherNotAvailable(t *testing.T) {
	matcher := NewCapMatcher(protocol.LogsCap, "logs")
	state := protocol.UpstreamState{Caps: mapset.NewThreadUnsafeSet[protocol.Cap](protocol.WsCap, protocol.NewHeadsCap)}

	resp := matcher.Match("1", &state)

	assert.IsType(t, MethodResponse{}, resp)
	assert.Equal(t, MethodType, resp.Type())
	assert.Equal(t, "method logs is not supported", resp.Cause())
}

func TestCapMatcherNilCaps(t *testing.T) {
	matcher := NewCapMatcher(protocol.NewHeadsCap, "newHeads")

	resp := matcher.Match("1", &protocol.UpstreamState{})

	assert.Equal(t, MethodType, resp.Type())
}

func TestMatcherFilter(t *testing.T) {
	filter := matcherFilter(NewMultiMatcher(NewStatusMatcher(), NewCapMatcher(protocol.NewHeadsCap, "newHeads")))

	ok := protocol.UpstreamState{Status: protocol.Available, Caps: mapset.NewThreadUnsafeSet[protocol.Cap](protocol.NewHeadsCap)}
	assert.True(t, filter("1", &ok))

	noCap := protocol.UpstreamState{Status: protocol.Available, Caps: mapset.NewThreadUnsafeSet[protocol.Cap]()}
	assert.False(t, filter("1", &noCap))

	unavailable := protocol.UpstreamState{Status: protocol.Unavailable, Caps: mapset.NewThreadUnsafeSet[protocol.Cap](protocol.NewHeadsCap)}
	assert.False(t, filter("1", &unavailable))
}

func TestUpstreamIndexMatcher(t *testing.T) {
	matcher := NewUpstreamIndexMatcher("index")
	state := protocol.UpstreamState{UpstreamIndex: "index"}

	resp := matcher.Match("1", &state)

	assert.Equal(t, SuccessResponse{}, resp)
	assert.Equal(t, SuccessType, resp.Type())
}

func TestUpstreamIndexMatcherNotExist(t *testing.T) {
	matcher := NewUpstreamIndexMatcher("not-exist")
	state := protocol.UpstreamState{UpstreamIndex: "index"}

	resp := matcher.Match("1", &state)

	assert.IsType(t, UpstreamIndexResponse{}, resp)
	assert.Equal(t, UpstreamIndexType, resp.Type())
	assert.Equal(t, "no upstream with index not-exist", resp.Cause())
}

func TestSelectorLabelExistsHeightSlotAndLowerMatchers(t *testing.T) {
	methodsMock := mocks.NewMethodsMock()
	state := protocol.DefaultUpstreamState(methodsMock, mapset.NewThreadUnsafeSet[protocol.Cap](), "", nil, nil)
	state.Labels.AddLabel("region", "us")
	state.HeadData = protocol.NewBlockWithHeights(100, 50)

	assert.Equal(t, SuccessType, NewLabelMatcher("region", []string{"us", "eu"}).Match("up", &state).Type())
	assert.Equal(t, SuccessType, NewLabelExistsMatcher("region").Match("up", &state).Type())
	assert.Equal(t, SuccessType, NewHeightMatcher(99).Match("up", &state).Type())
	assert.Equal(t, SuccessType, NewSlotHeightMatcher(50).Match("up", &state).Type())

	lower := NewLowerHeightMatcher(90, protocol.StateBound, 10, 5, func(upstreamId string, boundType protocol.LowerBoundType, timeOffset int64) int64 {
		assert.Equal(t, "up", upstreamId)
		assert.Equal(t, protocol.StateBound, boundType)
		assert.Equal(t, int64(10), timeOffset)
		return 94
	})
	assert.Equal(t, SuccessType, lower.Match("up", &state).Type())
	assert.Contains(t, NewLowerHeightMatcher(90, protocol.StateBound, 0, 0, nil).Match("up", &state).Cause(), "cannot be predicted")
}

func TestSelectorCompositionAndCause(t *testing.T) {
	methodsMock := mocks.NewMethodsMock()
	state := protocol.DefaultUpstreamState(methodsMock, mapset.NewThreadUnsafeSet[protocol.Cap](), "", nil, nil)
	state.Labels.AddLabel("region", "us")

	andMatchers, _ := buildSelectorRouting([]protocol.RequestSelector{protocol.RequestAndSelector{
		Children: []protocol.RequestSelector{
			protocol.RequestLabelSelector{Name: "region", Values: []string{"us"}},
			protocol.RequestExistsSelector{Name: "archive"},
		},
	}}, nil, nil)
	response := andMatchers[0].Match("up", &state)
	assert.Equal(t, SelectorType, response.Type())
	assert.Contains(t, response.Cause(), "Label archive does not exist")

	orMatchers, _ := buildSelectorRouting([]protocol.RequestSelector{protocol.RequestOrSelector{
		Children: []protocol.RequestSelector{
			protocol.RequestExistsSelector{Name: "archive"},
			protocol.RequestLabelSelector{Name: "region", Values: []string{"us"}},
		},
	}}, nil, nil)
	assert.Equal(t, SuccessType, orMatchers[0].Match("up", &state).Type())

	notMatchers, _ := buildSelectorRouting([]protocol.RequestSelector{protocol.RequestNotSelector{Child: protocol.RequestExistsSelector{Name: "archive"}}}, nil, nil)
	assert.Equal(t, SuccessType, notMatchers[0].Match("up", &state).Type())
}

func TestGroupLabelMatcher(t *testing.T) {
	groupLabels := map[string]mapset.Set[string]{
		"archive-up": mapset.NewThreadUnsafeSet("archive", "fast"),
		"full-up":    mapset.NewThreadUnsafeSet("full"),
		"plain-up":   mapset.NewThreadUnsafeSet[string](),
	}
	lookup := func(id string) mapset.Set[string] { return groupLabels[id] }
	matcher := NewGroupLabelMatcher([]string{"archive", "full"}, lookup)

	assert.Equal(t, SuccessType, matcher.Match("archive-up", nil).Type())
	assert.Equal(t, SuccessType, matcher.Match("full-up", nil).Type())

	response := matcher.Match("plain-up", nil)
	assert.Equal(t, SelectorType, response.Type())
	assert.Contains(t, response.Cause(), "none of group-labels [archive full]")
	// An upstream the supervisor does not know is never admitted.
	assert.Equal(t, SelectorType, matcher.Match("unknown-up", nil).Type())
	assert.Equal(t, SelectorType, NewGroupLabelMatcher([]string{"archive"}, nil).Match("archive-up", nil).Type())
}

// Without a supervisor there are no group-labels to resolve, so the compiled
// restriction admits nothing rather than everything.
func TestGroupLabelSelectorFailsClosedWithoutSupervisor(t *testing.T) {
	matchers, order := buildSelectorRouting([]protocol.RequestSelector{protocol.RequestGroupLabelSelector{Labels: []string{"archive"}}}, nil, nil)
	assert.Nil(t, order)
	assert.Len(t, matchers, 1)
	assert.Equal(t, SelectorType, matchers[0].Match("up", nil).Type())
}

func TestVersionRangeMatcher(t *testing.T) {
	methodsMock := mocks.NewMethodsMock()
	state := protocol.DefaultUpstreamState(methodsMock, mapset.NewThreadUnsafeSet[protocol.Cap](), "", nil, nil)
	state.Labels.AddLabel("client_version", "v1.13.5-stable-916d6a44")

	assert.Equal(t, SuccessType, NewVersionRangeMatcher("1.13.0", "").Match("up", &state).Type())
	assert.Equal(t, SuccessType, NewVersionRangeMatcher("", "v1.13.5").Match("up", &state).Type())
	assert.Equal(t, SuccessType, NewVersionRangeMatcher("1.13.5-stable-916d6a44", "1.14.0").Match("up", &state).Type())

	tooOld := NewVersionRangeMatcher("1.14.0", "").Match("up", &state)
	assert.Equal(t, SelectorType, tooOld.Type())
	assert.Equal(t, "version range from '1.14.0' to ''", tooOld.Cause())

	tooNew := NewVersionRangeMatcher("", "1.13.4").Match("up", &state)
	assert.Equal(t, SelectorType, tooNew.Type())
	assert.Equal(t, "version range from '' to '1.13.4'", tooNew.Cause())
}

func TestVersionRangeMatcherRejectsUnknownAndMissingVersions(t *testing.T) {
	methodsMock := mocks.NewMethodsMock()
	missing := protocol.DefaultUpstreamState(methodsMock, mapset.NewThreadUnsafeSet[protocol.Cap](), "", nil, nil)
	assert.Equal(t, SelectorType, NewVersionRangeMatcher("1.0.0", "").Match("up", &missing).Type())
	assert.Equal(t, SelectorType, NewVersionRangeMatcher("1.0.0", "").Match("up", nil).Type())

	unknown := protocol.DefaultUpstreamState(methodsMock, mapset.NewThreadUnsafeSet[protocol.Cap](), "", nil, nil)
	unknown.Labels.AddLabel("client_version", "unknown")
	assert.Equal(t, SelectorType, NewVersionRangeMatcher("", "9.0.0").Match("up", &unknown).Type())
}

func TestVersionRangeMatcherRejectsMalformedBounds(t *testing.T) {
	methodsMock := mocks.NewMethodsMock()
	state := protocol.DefaultUpstreamState(methodsMock, mapset.NewThreadUnsafeSet[protocol.Cap](), "", nil, nil)
	state.Labels.AddLabel("client_version", "1.13.5")

	// The emerald mapper rejects malformed bounds up front; the matcher still
	// fails closed if one reaches it another way.
	assert.Equal(t, SelectorType, NewVersionRangeMatcher("1.13", "").Match("up", &state).Type())
}

func TestUpstreamIdMatcher(t *testing.T) {
	matcher := NewUpstreamIdMatcher(mapset.NewThreadUnsafeSet("b", "a"))

	assert.Equal(t, SuccessType, matcher.Match("a", &protocol.UpstreamState{}).Type())

	miss := matcher.Match("c", &protocol.UpstreamState{})
	assert.Equal(t, SelectorType, miss.Type())
	assert.Equal(t, "Upstream id is not among the requested ones", miss.Cause())
}

func TestUpstreamKeyMatcher(t *testing.T) {
	matcher := NewUpstreamKeyMatcher("up1-4b945076de82")
	state := func(key, index string) *protocol.UpstreamState {
		return &protocol.UpstreamState{UpstreamKey: key, UpstreamIndex: index}
	}

	assert.Equal(t, SuccessType, matcher.Match("up1", state("up1-4b945076de82", "00003")).Type())
	// a replaced instance with the same key is the same upstream for a client
	assert.Equal(t, SuccessType, matcher.Match("up1", state("up1-4b945076de82", "00007")).Type())
	for name, response := range map[string]MatchResponse{
		"other hash":       matcher.Match("up1", state("up1-000000000000", "00003")),
		"other upstream":   matcher.Match("up2", state("up2-4b945076de82", "00003")),
		"the id alone":     matcher.Match("up1", state("up1", "00003")),
		"state has no key": matcher.Match("up1", state("", "00003")),
		"nil state":        matcher.Match("up1", nil),
	} {
		assert.Equal(t, SelectorType, response.Type(), name)
		assert.Equal(t, "Upstream is not the requested one", response.Cause(), name)
	}
}

// a state without a key must not be admitted by a selector without one
func TestUpstreamKeyMatcherWithAnEmptyKeyAdmitsNothing(t *testing.T) {
	matcher := NewUpstreamKeyMatcher("")

	assert.Equal(t, SelectorType, matcher.Match("up1", &protocol.UpstreamState{}).Type())
}
