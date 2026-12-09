package upstreams

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	mapset "github.com/deckarep/golang-set/v2"
	"github.com/drpcorg/nodecore/internal/config"
	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/pkg/test_utils/specs_utils"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReducerRunsTheHandlerOfTheEventAndReturnsItsChange(t *testing.T) {
	var calls []string
	publish := &protocol.HeadUpstreamEvent{}
	later := delayedEvent{after: time.Second, event: &protocol.UnbanMethodUpstreamStateEvent{Method: "a"}}
	reducer := &upstreamStateReducer{upstreamId: "id", admitted: true, handlers: []eventHandler{
		on(func(state protocol.UpstreamState, _ *protocol.BlockUpstreamStateEvent) stateChange {
			calls = append(calls, "block")
			return stateChanged(state)
		}),
		on(func(state protocol.UpstreamState, _ *protocol.HeadUpstreamStateEvent) stateChange {
			calls = append(calls, "head")
			state.UpstreamIndex = "changed"
			change := stateChanged(state)
			change.publish = publish
			change.later = []delayedEvent{later}
			return change
		}),
	}}

	next := reducer.apply(testUpstreamState(), &protocol.HeadUpstreamStateEvent{})

	assert.Equal(t, []string{"head"}, calls)
	assert.True(t, next.changed)
	assert.Equal(t, "changed", next.state.UpstreamIndex)
	assert.Same(t, publish, next.publish)
	assert.Equal(t, []delayedEvent{later}, next.later)
}

func TestReducerStopsAtTheFirstHandlerOfAnEvent(t *testing.T) {
	var calls []string
	handlerNamed := func(name string) eventHandler {
		return on(func(state protocol.UpstreamState, _ *protocol.HeadUpstreamStateEvent) stateChange {
			calls = append(calls, name)
			state.UpstreamIndex = name
			return stateChanged(state)
		})
	}
	reducer := &upstreamStateReducer{upstreamId: "id", admitted: true, handlers: []eventHandler{
		handlerNamed("first"),
		handlerNamed("second"),
	}}

	next := reducer.apply(testUpstreamState(), &protocol.HeadUpstreamStateEvent{})

	assert.Equal(t, []string{"first"}, calls, "an event has one handler")
	assert.Equal(t, "first", next.state.UpstreamIndex)
}

func TestReducerIgnoresAnEventWithoutHandler(t *testing.T) {
	reducer := &upstreamStateReducer{upstreamId: "id", admitted: true, handlers: []eventHandler{
		on(func(state protocol.UpstreamState, _ *protocol.BlockUpstreamStateEvent) stateChange {
			return stateChanged(state)
		}),
	}}

	next := reducer.apply(testUpstreamState(), &protocol.HeadUpstreamStateEvent{})

	assert.False(t, next.changed)
	assert.Nil(t, next.publish)
	assert.Empty(t, next.later)
}

func TestStateChangedPublishesTheStateItCarries(t *testing.T) {
	state := testUpstreamState()
	state.UpstreamIndex = "changed"

	change := stateChanged(state)

	assert.True(t, change.changed)
	stateEvent, ok := change.publish.(*protocol.StateUpstreamEvent)
	require.True(t, ok)
	assert.Equal(t, change.state, *stateEvent.State)
}

func TestStateUnchangedPublishesNothing(t *testing.T) {
	change := stateUnchanged(testUpstreamState())

	assert.False(t, change.changed)
	assert.Nil(t, change.publish)
	assert.Empty(t, change.later)
}

func TestReducerGateDropsOnlyThePublishWhileOut(t *testing.T) {
	later := delayedEvent{after: time.Second, event: &protocol.UnbanMethodUpstreamStateEvent{Method: "a"}}
	reducer := &upstreamStateReducer{upstreamId: "id", admitted: false, handlers: []eventHandler{
		on(func(state protocol.UpstreamState, _ *protocol.HeadUpstreamStateEvent) stateChange {
			state.UpstreamIndex = "changed"
			change := stateChanged(state)
			change.later = []delayedEvent{later}
			return change
		}),
	}}

	next := reducer.apply(testUpstreamState(), &protocol.HeadUpstreamStateEvent{})

	assert.Nil(t, next.publish, "an upstream that is out publishes nothing")
	assert.True(t, next.changed, "the change is still stored")
	assert.Equal(t, "changed", next.state.UpstreamIndex)
	assert.Equal(t, []delayedEvent{later}, next.later)
}

func TestReducerAnnouncesAChangeAsStateEventByDefault(t *testing.T) {
	reducer := &upstreamStateReducer{upstreamId: "id", admitted: true, handlers: []eventHandler{
		on(func(state protocol.UpstreamState, _ *protocol.HeadUpstreamStateEvent) stateChange {
			state.UpstreamIndex = "changed"
			return stateChanged(state)
		}),
	}}

	next := reducer.apply(testUpstreamState(), &protocol.HeadUpstreamStateEvent{})

	stateEvent, ok := next.publish.(*protocol.StateUpstreamEvent)
	require.True(t, ok)
	assert.Equal(t, "changed", stateEvent.State.UpstreamIndex)
}

// newTestReducer is a reducer with the real table, on a chain whose syncing lag is 6.
func newTestReducer(t *testing.T) *upstreamStateReducer {
	t.Helper()
	specs_utils.LoadMethodSpecs()
	return newUpstreamStateReducer(
		"id",
		newAvailabilityRule(protocol.Available, 6),
		newMethodsRule("id", "eth", &config.MethodsConfig{BanDuration: time.Minute}, nil),
	)
}

func TestReducerAdmitsAndRemovesOnce(t *testing.T) {
	reducer := newTestReducer(t)
	state := testUpstreamState()

	assert.Nil(t, reducer.apply(state, &protocol.FatalErrorUpstreamStateEvent{}).publish, "it starts out, so there is nothing to remove")

	admitted := reducer.apply(state, &protocol.ValidUpstreamStateEvent{})
	validEvent, ok := admitted.publish.(*protocol.ValidUpstreamEvent)
	require.True(t, ok)
	assert.Equal(t, state.Status, validEvent.State.Status)
	assert.False(t, admitted.changed, "admission does not change the state")
	assert.Nil(t, reducer.apply(state, &protocol.ValidUpstreamStateEvent{}).publish)

	removed := reducer.apply(state, &protocol.FatalErrorUpstreamStateEvent{})
	assert.IsType(t, &protocol.RemoveUpstreamEvent{}, removed.publish)
	assert.False(t, removed.changed)
	assert.Nil(t, reducer.apply(state, &protocol.FatalErrorUpstreamStateEvent{}).publish)
}

func TestReducerStoresAChangeWhileOutAndPublishesItOnReturn(t *testing.T) {
	reducer := newTestReducer(t)

	whileOut := reducer.apply(testUpstreamState(), &protocol.StatusUpstreamStateEvent{Status: protocol.Unavailable})
	assert.True(t, whileOut.changed)
	assert.Nil(t, whileOut.publish)

	back := reducer.apply(whileOut.state, &protocol.ValidUpstreamStateEvent{})
	validEvent, ok := back.publish.(*protocol.ValidUpstreamEvent)
	require.True(t, ok)
	assert.Equal(t, protocol.Unavailable, validEvent.State.Status)

	whileIn := reducer.apply(back.state, &protocol.StatusUpstreamStateEvent{Status: protocol.Available})
	stateEvent, ok := whileIn.publish.(*protocol.StateUpstreamEvent)
	require.True(t, ok)
	assert.Equal(t, protocol.Available, stateEvent.State.Status)
}

func TestReducerPassesOnWhatAHandlerAsksFor(t *testing.T) {
	reducer := newTestReducer(t)
	state := reducer.apply(testUpstreamState(), &protocol.ValidUpstreamStateEvent{}).state

	head := reducer.apply(state, &protocol.HeadUpstreamStateEvent{HeadData: protocol.NewBlockWithHeight(7)})
	assert.IsType(t, &protocol.HeadUpstreamEvent{}, head.publish)

	ban := reducer.apply(state, &protocol.BanMethodUpstreamStateEvent{Method: "eth_call"})
	require.Len(t, ban.later, 1)
	assert.Equal(t, time.Minute, ban.later[0].after)
}

func TestReducerConditionsAreAdmissionPlusWhatReportersAdd(t *testing.T) {
	reducer := newTestReducer(t)
	state := testUpstreamState()
	assert.Equal(t, needs(syncedCondition), reducer.conditions())

	state = reducer.apply(state, &protocol.StatusUpstreamStateEvent{Status: protocol.Syncing}).state
	assert.Equal(t, needs(), reducer.conditions(), "a verdict is remembered while out")

	state = reducer.apply(state, &protocol.ValidUpstreamStateEvent{}).state
	assert.Equal(t, needs(admittedCondition), reducer.conditions())

	state = reducer.apply(state, &protocol.StatusUpstreamStateEvent{Status: protocol.Available}).state
	reducer.apply(state, &protocol.HeadLagUpstreamStateEvent{Lag: 100})
	assert.Equal(t, needs(admittedCondition, syncedCondition), reducer.conditions(), "a lag is not a verdict")
}

func TestReducerWithoutReportersHoldsOnlyAdmission(t *testing.T) {
	reducer := &upstreamStateReducer{upstreamId: "id", admitted: true}

	assert.Equal(t, needs(admittedCondition), reducer.conditions(), "a condition nobody reports does not hold")
}

func TestReducerTableHandlesEveryStateEvent(t *testing.T) {
	reducer := newTestReducer(t)
	events := []protocol.AbstractUpstreamStateEvent{
		&protocol.StatusUpstreamStateEvent{Status: protocol.Unavailable},
		&protocol.HeadLagUpstreamStateEvent{Lag: 1},
		&protocol.BanMethodUpstreamStateEvent{Method: "eth_call"},
		&protocol.UnbanMethodUpstreamStateEvent{Method: "eth_call"},
		&protocol.UnsupportedMethodsUpstreamStateEvent{Methods: mapset.NewThreadUnsafeSet("trace_block")},
		&protocol.HeadUpstreamStateEvent{HeadData: protocol.NewBlockWithHeight(1)},
		&protocol.BlockUpstreamStateEvent{Block: protocol.NewBlockWithHeight(1), BlockType: protocol.FinalizedBlock},
		&protocol.LabelsUpstreamStateEvent{Labels: lo.T2("region", "us-east-1")},
		&protocol.CapsUpstreamStateEvent{Caps: mapset.NewThreadUnsafeSet(protocol.WsCap)},
		&protocol.LowerBoundUpstreamStateEvent{Data: protocol.NewLowerBoundData(42, 100, protocol.BlockBound)},
	}

	declared := stateEventTypesDeclaredInProtocol(t)
	listed := lo.Map(events, func(event protocol.AbstractUpstreamStateEvent, _ int) string {
		return strings.TrimPrefix(fmt.Sprintf("%T", event), "*protocol.")
	})
	// the two events of the admission gate are handled outside the table
	listed = append(listed, "ValidUpstreamStateEvent", "FatalErrorUpstreamStateEvent")
	slices.Sort(listed)
	require.Equal(t, declared, listed, "every state event of package protocol must be listed here")

	for _, event := range events {
		handled := lo.CountBy(reducer.handlers, func(handle eventHandler) bool {
			_, ok := handle(testUpstreamState(), event)
			return ok
		})
		assert.Equalf(t, 1, handled, "%T must have exactly one line in the table", event)
	}
}

// stateEventTypesDeclaredInProtocol reads the source of package protocol and returns the
// sorted names of the types that are a state event: those with the upstreamStateEvent
// marker method. The marker is unexported, so no other package can declare one, but any
// file of the package can.
func stateEventTypesDeclaredInProtocol(t *testing.T) []string {
	t.Helper()
	const protocolDir = "../protocol"
	entries, err := os.ReadDir(protocolDir)
	require.NoError(t, err)

	var names []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(protocolDir, entry.Name()), nil, 0)
		require.NoError(t, err)

		for _, decl := range file.Decls {
			method, ok := decl.(*ast.FuncDecl)
			if !ok || method.Recv == nil || method.Name.Name != "upstreamStateEvent" {
				continue
			}
			receiver := method.Recv.List[0].Type
			if pointer, ok := receiver.(*ast.StarExpr); ok {
				receiver = pointer.X
			}
			names = append(names, receiver.(*ast.Ident).Name)
		}
	}
	require.NotEmpty(t, names, "no state event found: has package protocol moved?")
	slices.Sort(names)
	return names
}

func TestReducerResetCallsEveryResetter(t *testing.T) {
	reducer := newTestReducer(t)
	state := reducer.apply(testUpstreamState(), &protocol.StatusUpstreamStateEvent{Status: protocol.Syncing}).state
	state = reducer.apply(state, &protocol.BanMethodUpstreamStateEvent{Method: "eth_call"}).state
	require.Equal(t, needs(), reducer.conditions())

	reducer.reset()

	assert.Equal(t, needs(syncedCondition), reducer.conditions(), "the availability rule forgot the verdict")
	assert.False(t, reducer.apply(state, &protocol.UnbanMethodUpstreamStateEvent{Method: "eth_call"}).changed,
		"the methods rule forgot the ban")
}

func TestReducerResetLeavesAdmissionAlone(t *testing.T) {
	reducer := newTestReducer(t)
	reducer.apply(testUpstreamState(), &protocol.ValidUpstreamStateEvent{})

	reducer.reset()

	assert.True(t, reducer.admitted)
}
