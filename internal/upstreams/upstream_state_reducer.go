package upstreams

import (
	"time"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/pkg/utils"
	"github.com/rs/zerolog/log"
)

// stateChange is what one event did: a handler returns it, the reducer passes it through the
// admission gate, and the state loop acts on it.
type stateChange struct {
	state protocol.UpstreamState
	// changed: the event altered the state. When it is false, state is the one the handler
	// was given, so there is nothing to store.
	changed bool
	// publish is the event that tells subscribers; nil means there is nothing to tell them
	publish protocol.UpstreamEventType
	// later are events to put back into the pipeline after a delay
	later []delayedEvent
}

type delayedEvent struct {
	after time.Duration
	event protocol.AbstractUpstreamStateEvent
}

// eventHandler handles one kind of event. The second value is false when the event is of
// another kind.
//
// A handler does not know whether the upstream is admitted, publishes nothing itself, starts
// no timer and touches no processor: it only says what the event does to the state and how
// subscribers would be told.
type eventHandler func(state protocol.UpstreamState, event protocol.AbstractUpstreamStateEvent) (stateChange, bool)

// upstreamStateReducer turns one state event into what the loop must do. It holds the table
// of handlers and the admission gate, and no other logic of its own.
type upstreamStateReducer struct {
	upstreamId string
	// admitted: the upstream is published to its chain
	admitted bool

	// handlers is every state event and what handles it: one line per event
	handlers []eventHandler
	// reporters are the rules that know whether a run condition holds
	reporters []conditionReporter
	// resetters are the rules that hold memory about the node
	resetters []utils.Resetter
}

// newUpstreamStateReducer builds the reducer with the table of handlers: the one place that
// says which state events exist and who handles each. Adding an event is the event, its
// handler (a method of a rule if it needs memory) and one line here. The upstream starts
// out: it is admitted by a ValidUpstreamStateEvent.
func newUpstreamStateReducer(upstreamId string, availability *availabilityRule, upstreamMethods *methodsRule) *upstreamStateReducer {
	return &upstreamStateReducer{
		upstreamId: upstreamId,
		handlers: []eventHandler{
			on(availability.probeVerdict), // Status
			on(availability.lagChanged),   // HeadLag
			on(upstreamMethods.ban),       // BanMethod
			on(upstreamMethods.unban),     // UnbanMethod
			on(upstreamMethods.detected),  // UnsupportedMethods
			on(headChanged),               // Head
			on(blockChanged),              // Block
			on(labelsChanged),             // Labels
			on(capsChanged),               // Caps
			on(lowerBoundChanged),         // LowerBound
		},
		reporters: []conditionReporter{availability},
		resetters: []utils.Resetter{availability, upstreamMethods},
	}
}

// on makes an eventHandler from a function written for one event type.
func on[E protocol.AbstractUpstreamStateEvent](handle func(protocol.UpstreamState, E) stateChange) eventHandler {
	return func(state protocol.UpstreamState, event protocol.AbstractUpstreamStateEvent) (stateChange, bool) {
		typed, ok := event.(E)
		if !ok {
			return stateChange{}, false
		}
		return handle(state, typed), true
	}
}

func stateUnchanged(state protocol.UpstreamState) stateChange {
	return stateChange{state: state}
}

// stateChanged is a change that subscribers are told about with the usual
// StateUpstreamEvent. A handler with an event type of its own replaces publish.
func stateChanged(state protocol.UpstreamState) stateChange {
	return stateChange{state: state, changed: true, publish: &protocol.StateUpstreamEvent{State: &state}}
}

// apply runs one event. The two admission events open and close the gate and do not change
// the state; every other event goes to its handler in the table, and what the handler did
// goes through the gate.
func (r *upstreamStateReducer) apply(state protocol.UpstreamState, event protocol.AbstractUpstreamStateEvent) stateChange {
	switch event.(type) {
	case *protocol.ValidUpstreamStateEvent:
		return r.admit(state)
	case *protocol.FatalErrorUpstreamStateEvent:
		return r.remove(state)
	}

	// an event has one handler, so the first that takes it is the only one
	for _, handle := range r.handlers {
		if change, ok := handle(state, event); ok {
			return r.gate(change)
		}
	}
	log.Warn().Msgf("upstream '%s' has no handler for state event %T", r.upstreamId, event)
	return r.gate(stateUnchanged(state))
}

// conditions is the run conditions that hold now: admission, which the reducer knows
// itself, plus what every reporter says.
func (r *upstreamStateReducer) conditions() runConditions {
	held := needs()
	if r.admitted {
		held |= admittedCondition
	}
	for _, reporter := range r.reporters {
		held |= reporter.conditions()
	}
	return held
}

// reset makes every rule forget what it has learned about the node. Admission is not
// memory about the node and is left as it is.
func (r *upstreamStateReducer) reset() {
	for _, resetter := range r.resetters {
		resetter.Reset()
	}
}

// gate is the only place where admission meets a change: the change is always kept, and it
// is published only while the upstream is admitted.
func (r *upstreamStateReducer) gate(change stateChange) stateChange {
	if !r.admitted {
		change.publish = nil
	}
	return change
}

func (r *upstreamStateReducer) admit(state protocol.UpstreamState) stateChange {
	if r.admitted {
		return stateUnchanged(state)
	}
	// Info and not Warn: every upstream is admitted this way, at its start too
	log.Info().Msgf("upstream '%s' settings are valid", r.upstreamId)
	r.admitted = true
	return stateChange{state: state, publish: &protocol.ValidUpstreamEvent{State: &state}}
}

func (r *upstreamStateReducer) remove(state protocol.UpstreamState) stateChange {
	if !r.admitted {
		return stateUnchanged(state)
	}
	log.Warn().Msgf("upstream '%s' settings are invalid, it will be stopped", r.upstreamId)
	r.admitted = false
	return stateChange{state: state, publish: &protocol.RemoveUpstreamEvent{}}
}
