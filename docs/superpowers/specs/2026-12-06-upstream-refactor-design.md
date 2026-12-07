# GenericUpstream refactor: one owner for every decision about an upstream's state

**Date:** 2026-12-06
**Branch:** `upstream_ref`
**Status:** approved and implemented 2026-12-06. Revised the same day after implementation: run conditions replaced the phase struct (section 4), the list of them per processor is named processor requirements instead of a schedule, the handlers and the reducer share one result type, `stateChange` (sections 1 and 3), an event has exactly one handler (section 3), and the `upConfig` field was dropped (section 7).

## Problem

`GenericUpstream` (`internal/upstreams/upstream.go`, `upstream_events.go`) is hard to read and
harder to extend. Three things make it so.

**Whether an upstream is in or out has three owners.** `Start()` decides it once and starts the
processors itself. The state loop keeps its own copy in a local variable. The processors are
started and stopped later by the upstream supervisor, which reacts to an event the upstream
published and calls back `PartialStop()` / `Resume()` from its own goroutine. Because of that the
processor aggregator is driven from two goroutines, the loop has to ask a processor whether it is
running before it touches it, and any logic that must run "when the upstream is admitted" has to
be written twice, once in `Start()` and once in the loop.

**The loop's memory is closure variables.** `bannedMethods`, `unsupportedMethods`,
`validUpstream` and `baseAvail` are locals of `processStateEvents`, with `headLag` as an atomic
on the struct. They belong to unrelated subjects (methods, availability, admission) but share one
function. Each case leaves the `switch` in its own way, and the final "publish only if valid"
gate applies to some cases and not to others. None of it can be tested without a goroutine, a
channel and timeouts.

**Event logic lives in two places.** Every state event implements `Same` and `ProcessEvent`, but
seven of the twelve implement them as no-ops, because what they do depends on the loop's memory.
`StatusUpstreamStateEvent` carries either a probe verdict or a head lag, told apart by whether a
pointer is nil.

The struct itself has 15 fields, and the test constructor takes 10 positional parameters, two of
them pointers to a channel and to a func.

The history of these files shows what the next changes will look like. Changes of four kinds
keep arriving: a new observed fact about the node, a new rule that combines several facts, a new
rule about when things run, a new identity field. The second and third kinds caused nearly all
the complexity above, and an earlier refactoring of this code did not stop it from growing back.
So the aim is not to move fields into new structs. It is to give each kind of change one obvious
place.

## Goals

1. One goroutine, the state loop, changes the upstream's state, the memory behind it, and
   whether a processor runs.
2. Each rule that needs memory is a small type of its own that knows nothing about the others.
   A new rule is added without editing the reducer or the loop.
3. Admission is decided in one place and has one effect: whether a change is published.
4. Which processor runs when is written down once, as data.
5. Every state event is handled in the same way, and one table says which events exist and
   who handles each. Adding an event is the event, a handler and one line in that table.
6. Rules, the reducer and the processor requirements are testable as plain function calls.
7. `GenericUpstream` keeps identity, connectors, lifecycle and its public methods, and nothing
   else.

## Non-goals

- The processor aggregator (`event_processors.UpstreamProcessorAggregator`) is not changed: its
  map, the `EventProcessorType` enum, `Type()`, the constructor, the lookups with their type
  assertions, `StartProcessor` and `StopProcessor` all stay. The one edit is the removal of
  `IsProcessorRunning`, which lost its only caller.
- No processor's internals change, and neither does `SetEmitter`.
- The chain supervisor and the published `UpstreamEvent` types are not changed.
- The lower-bound acceptance rules stay duplicated between the state pipeline and
  `LowerBoundProcessor`, with their TODO.
- The admission round of provider mode and the reset of a returning upstream are separate work.
  This design only has to make them easy to add.
- The five identity fields of the struct stay flat.
- The emitter still blocks on a full channel after the loop has stopped, as today.

## Anti-goals

- A reducer that becomes the new heavy object: one struct that gains a field and a case with
  every feature.
- A second driver of the processors beside the state loop, under any name.
- A rule that has to check admission itself.

## Constraints

- `event_processors` is imported by `upstreams`, so the state events cannot move into package
  `upstreams`. They stay in `internal/protocol`.
- Processor lifecycles are built on the context given to `NewGenericUpstream`, not on the run
  context of the upstream's own lifecycle. A processor refuses to start on a cancelled context;
  the teardown relies on that.
- `GenericLifecycle.Start` and `Stop` are idempotent, so a processor may be told to start while
  running and to stop while stopped.
- `GenericUpstream` is the only implementation of the `Upstream` interface.
- The repository's Go conventions apply to all new code: exported before unexported, no
  nil-receiver guards, `new(x)` for pointers, no local named like a package-level identifier, no
  reflection into unexported fields in tests.

## Approaches

| # | Approach | Trade-off | Verdict |
|---|----------|-----------|---------|
| A | Extract only: loop locals into one struct, no change of ownership | Smallest diff, but the three owners of admission stay, which is what hurts new logic most | Rejected |
| B | A, plus the upstream owns its admission and drives its own processors | Fixes ownership, keeps the half-honest event interface | Superseded by C |
| C | B, plus the event model is made honest | Largest diff, one pull request | **Chosen**, with the refinements below |

Refinements made while working C out:

| Question | Considered | Chosen | Why |
|----------|-----------|--------|-----|
| Where does the logic of memory-free events live? | On the event, as `Same` / `ProcessEvent`, with one generic path for such events | In handler functions, like every other event | Two mechanisms left it unclear where a new event goes. With one, the answer is always the same |
| How is memory organised? | One reducer struct with all of it | One type per rule: availability, methods | A single struct grows with every feature and lets any handler read any field |
| How does an event reach its handler? | A `switch` in the reducer naming each rule; a list of rules behind a `stateRule` interface, each with its own inner `switch` | One table of typed handlers | The `switch` edits the reducer for every rule. The interface hides who handles what inside each rule. The table needs neither and is the single list of events |
| What happens to the aggregator? | Typed struct of processors replacing the map | Untouched | The map is adequate; the problem was who calls it |
| What decides whether a processor runs? | A struct of booleans, one per question; a phase struct holding raw values (admission, the probe verdict) with a rule function per processor | A set of named run conditions, and per processor the conditions it needs | The phase struct was a bag of unrelated values filled through a pointer, with no visible rule for who sets what. Named conditions have one owner each and make what a processor requires plain data |

## Design

### Overview

| Piece | Its one job | File |
|-------|-------------|------|
| State events | Describe something that happened, as plain data | `internal/protocol/upstream_state_events.go` |
| Handlers without memory | Head, block, labels, caps, lower bound | `internal/upstreams/upstream_state_handlers.go` |
| `availabilityRule` | Probe verdict and head lag give the status | `internal/upstreams/upstream_availability_rule.go` |
| `methodsRule` | Bans, detection and config give the method set | `internal/upstreams/upstream_methods_rule.go` |
| `upstreamStateReducer` | Holds the table of handlers, runs an event through it and applies the admission gate | `internal/upstreams/upstream_state_reducer.go` |
| Run conditions and the processor requirements | Say which conditions each processor needs in order to run | `internal/upstreams/upstream_run_conditions.go` |
| `upstreamStatePipeline` | Channel, stored state, subscribers, the loop | `internal/upstreams/upstream_state_pipeline.go` |
| `GenericUpstream` | Identity, connectors, lifecycle, public methods | `internal/upstreams/upstream.go` |

`upstream_events.go` is deleted. All new types are unexported and live in package `upstreams`.
The type and function names below are the intended ones; a name that collides with an existing
identifier of the package is the builder's to adjust.

### 1. Events

Every state event becomes plain data. What an event does to the state is decided by its handler
(see 2 and 3), never by the event.

```go
// AbstractUpstreamStateEvent is something that happened to an upstream. It is data only.
type AbstractUpstreamStateEvent interface {
	upstreamStateEvent()
}
```

- `Same` and `ProcessEvent` are deleted from every event, including `Block`, `Labels`, `Caps`
  and `LowerBound`, whose logic moves into handlers unchanged.
- `StatusUpstreamStateEvent` keeps only `Status`. The new `HeadLagUpstreamStateEvent{Lag int64}`
  carries the lag. The `headLag` atomic on the upstream is removed: the lag travels in the event.
- `InitUpstreamStateEvent` is deleted.

### 2. Handlers and rules

A handler is a function written for one event type. It takes the state and the event and says
what changed:

```go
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
```

A handler does not know whether the upstream is admitted, publishes nothing itself, starts no
timer and touches no processor. It builds its result with one of two helpers:
`stateUnchanged(state)`, which publishes nothing, and `stateChanged(state)`, which sets
`publish` to the usual `StateUpstreamEvent` carrying that state. A handler with an event type of
its own replaces `publish`.

There is one result type for the handlers, the reducer and the loop. `publish == nil` means the
same everywhere: nothing is told to subscribers.

To sit in one table, handlers of different event types are wrapped into one function type. The
wrapper takes the event type from the handler's own parameter:

```go
// eventHandler handles one kind of event. The second value is false when the event is of
// another kind.
type eventHandler func(state protocol.UpstreamState, event protocol.AbstractUpstreamStateEvent) (stateChange, bool)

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
```

**Handlers that need memory are methods of a rule.** A rule is a small type that owns the memory
behind one part of the state. Rules do not read each other's memory.

`availabilityRule` holds `syncingLag` (the chain's `Lags.Syncing`), `probeStatus` (the last
verdict of the health probes, initially the `Status` of the initial state) and `headLag`
(initially 0).

- `probeVerdict(state, *StatusUpstreamStateEvent)` stores `probeStatus`.
- `lagChanged(state, *HeadLagUpstreamStateEvent)` stores `headLag`.
- Both then derive `protocol.StatusByLag(headLag, probeStatus, syncingLag)`. The state changes
  only if that differs from `state.Status`.

`methodsRule` holds the upstream id (for logs), the method spec name of the chain, the
upstream's `MethodsConfig`, the connector types, and the sets `banned` and `unsupported`.

- `ban(state, *BanMethodUpstreamStateEvent)`: ignored if the method is already banned or
  force-enabled by the config. Otherwise it is added to `banned`, the method set is rebuilt, and
  the handler asks through `later` for an `UnbanMethodUpstreamStateEvent` after `BanDuration`.
- `unban(state, *UnbanMethodUpstreamStateEvent)`: ignored if the method is not banned. Otherwise
  it is removed and the set rebuilt.
- `detected(state, *UnsupportedMethodsUpstreamStateEvent)`: ignored if the set equals
  `unsupported`. Otherwise it replaces it, each force-enabled method in it is logged as today,
  and the set is rebuilt.
- Rebuilding is today's `newUpstreamMethods`, moved here: spec, minus unsupported, minus
  config-disabled, minus banned, plus config-enabled.

The log lines of bans, unbans and force-enabled warnings keep their text and level.

**Handlers that need no memory are plain functions.** Each carries the logic its event has
today in `Same` and `ProcessEvent`, unchanged:

| Handler | Event | Ignored when | Otherwise |
|---------|-------|--------------|-----------|
| `headChanged` | `Head` | never | sets `HeadData`; sets `publish` to `HeadUpstreamEvent{Status, Head}` instead of the usual event |
| `blockChanged` | `Block` | the stored block of that type equals it | stores it in a copy of `BlockInfo` |
| `labelsChanged` | `Labels` | the label already has that value | stores it in a copy of `Labels` |
| `capsChanged` | `Caps` | both sets are non-nil and equal | stores a clone of the set |
| `lowerBoundChanged` | `LowerBound` | the bound is above the head (slot bounds excepted), a repeat, or lower than the current one unless it is 1 | stores it in a copy of `LowerBoundsInfo` |

The lower-bound acceptance check becomes a function named for what it tests. Its TODO about the
same rules living in `LowerBoundProcessor` moves with it.

A rule that knows whether a run condition holds (see 4) implements one small interface.
`availabilityRule` does: it reports the node as synced unless the last probe verdict is
`Syncing`.

```go
// conditionReporter knows whether some run conditions hold.
type conditionReporter interface {
	// conditions returns the ones that hold now, out of those the reporter knows about
	conditions() runConditions
}
```

### 3. Reducer

```go
type upstreamStateReducer struct {
	upstreamId string
	// admitted: the upstream is published to its chain
	admitted bool

	// handlers is every state event and what handles it, in the order they run
	handlers  []eventHandler
	reporters []conditionReporter
}
```

**The table.** The reducer is built with the list of handlers, written once where the upstream
is assembled. It is the one place that says which events exist and who handles each:

```go
handlers: []eventHandler{
	on(availability.probeVerdict), // Status
	on(availability.lagChanged),   // HeadLag
	on(methods.ban),               // BanMethod
	on(methods.unban),             // UnbanMethod
	on(methods.detected),          // UnsupportedMethods
	on(headChanged),               // Head
	on(blockChanged),              // Block
	on(labelsChanged),             // Labels
	on(capsChanged),               // Caps
	on(lowerBoundChanged),         // LowerBound
},
reporters: []conditionReporter{availability},
```

Adding an event is always the same three things: the event struct, a handler function (a method
of a rule if it needs memory), and one line in this table.

**`apply(state, event)`:**

1. `ValidUpstreamStateEvent`: if already admitted, nothing. Otherwise `admitted = true` and
   `ValidUpstreamEvent` is published with a snapshot of the state. The state is not changed.
2. `FatalErrorUpstreamStateEvent`: if not admitted, nothing. Otherwise `admitted = false` and
   `RemoveUpstreamEvent` is published. The state is not changed.
3. Any other event goes to its handler in the table. An event has exactly one handler: the
   reducer takes the first line that matches and does not look further.
4. If no handler matched, a warning is logged with the event's type and the state is left as it
   is. An event without a line in the table is then visible at once instead of being silently
   dropped.
5. The handler's change goes through the gate.

The two admission events are the only ones outside the table. They do not change the state: they
open and close the gate every other result passes through. The reducer starts with
`admitted == false`.

A list is used and not a map keyed by event type: such a map needs reflection or a kind
enumeration on every event, and each handler would have to cast the event back. The list is
at most ten type checks per event.

Two handlers for one event are not supported. Nothing needs them today, and merging two changes
would need rules (whose `publish` wins) that no real case could be checked against. A test
checks that every event type has exactly one line in the table.

**The gate** is the only place where admission meets a change, and it is one statement: while
the upstream is not admitted, `publish` is cleared. A change is always stored. While the upstream
is out, every event is therefore handled exactly as while it is admitted, and only publishing
waits. `apply`, `admit` and `remove` return the same `stateChange` the handlers do.

The reducer also says which run conditions hold (see 4). It knows admission itself and adds
what every reporter says:

```go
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
```

### 4. When processors run

```go
// runConditions is a set of things that are true about the upstream right now.
type runConditions uint8

const (
	// admittedCondition: the upstream is published to its chain
	admittedCondition runConditions = 1 << iota
	// syncedCondition: the health probes do not say the node is syncing
	syncedCondition
)

// processorRequirement is one processor and the conditions it needs in order to run.
type processorRequirement struct {
	processorType event_processors.EventProcessorType
	// needed: the processor runs while all of these hold
	needed runConditions
}
```

A processor runs while all the conditions it needs hold. `needs(...)` puts conditions together,
and `needs()` is the empty set, which always holds.

Each condition has one owner that says whether it holds: the reducer for `admittedCondition`,
`availabilityRule` for `syncedCondition`. The set is never updated in place. After every event
the loop collects it again and compares it with the previous one; processors are touched only
when it differs. A condition nobody reports does not hold.

`syncedCondition` is about the probes' verdict and not about the published status: the published
status also turns `Syncing` when a node is merely behind on blocks, and the head must keep
running then. Any verdict but `Syncing` counts as synced.

A processor can only require that all of its conditions hold. "Not X" or "X or Y" is expressed
by a condition of its own.

The processor requirements are a list of `{processor type, needed conditions}`, built once from the chain's
`PauseHeadWhileSyncing()` answer. The order of the list is the order processors are started in:

| Processor | Needs |
|-----------|-------|
| Settings validator | nothing: it runs for the whole life of the upstream |
| Head | admitted and synced, if the chain pauses its head while syncing; otherwise admitted |
| Block, Health, Lower bounds, Labels, Caps, Methods | admitted |

`runProcessors(held)` walks the list and calls the aggregator's `StartProcessor` for every entry
whose conditions all hold and `StopProcessor` for every other one. Only the state loop calls it.

This replaces `PartialStop`, `Resume`, `toggleHeadOnSyncing` and the `pauseHeadWhileSyncing`
field.

### 5. Pipeline

`upstreamStatePipeline` holds the upstream id and chain (for the published event), the event
channel (buffer 1000, as today), the stored state, the subscription manager, the reducer, the
aggregator and the processor requirements. `emit(event)` puts an event into the channel; it is what the
aggregator's processors get through `SetEmitter`.

The loop:

1. Before the first event: `held := reducer.conditions()`, `runProcessors(held)`. The upstream
   is out, so only the settings validator starts.
2. For each event: `next := reducer.apply(current, event)`.
3. If `reducer.conditions()` differs from `held`, remember it and call `runProcessors`.
4. For each entry of `next.later`, start a timer that emits the event after the delay.
5. If `next.changed`, store `next.state`.
6. If `next.publish` is not nil, publish it to subscribers.

Once the context is cancelled the loop acts on nothing more: it checks the context before the
first step and again after reading an event, because a `select` with the cancelled context and a
queued event both ready picks at random.

Processors are driven in step 3, before the publish of step 6. The loop handles one event to the
end before it reads the next, so whatever just-started processors emit waits in the channel:
subscribers see "admitted" before the first state update and "removed" after the last one.

### 6. Start, stop and the supervisor

`Start()`, inside the lifecycle's start function:

1. Start the connectors.
2. Ask the aggregator for a settings verdict, synchronously, as today.
3. If there is a settings validator and its verdict is fatal: log the error and return the
   teardown with an error. The upstream does not start, as today.
4. If there is no settings validator, or the verdict is valid: emit a
   `ValidUpstreamStateEvent`. Otherwise log that the upstream is not valid yet.
5. Start the loop goroutine and return the teardown.

The first verdict is thus an ordinary event, and the loop admits the upstream through the same
path it uses for an upstream that recovers later.

The teardown cancels the upstream's construction context, stops every processor that has a requirement
and stops the connectors. It runs on the goroutine that calls `Stop`, so it can overlap with the
loop for a moment. The context is cancelled first, and two things then keep the loop from
starting a processor again: it acts on no event once the context is cancelled, and the
processors `NewGenericUpstream` builds are on that same context, so they refuse to start.
Processors handed to `NewGenericUpstreamWithParams` are built elsewhere and have only the first
guard.

`Resume()` and `PartialStop()` are removed from the `Upstream` interface and from
`GenericUpstream`. The upstream supervisor's `switch` that called them is deleted; it only
forwards events to the chain supervisor.

### 7. The struct and its constructors

```go
type GenericUpstream struct {
	// identity, set once
	id               string
	configuredChain  *chains.ConfiguredChain
	upstreamIndexHex string
	vendorType       UpstreamVendor
	groupLabels      mapset.Set[string]

	apiConnectors       []connectors.ApiConnector
	state               *upstreamStatePipeline
	processorAggregator *event_processors.UpstreamProcessorAggregator
	upstreamCtx         *upstreamCtx
}
```

The upstream's config is not kept on the struct: after construction nothing reads it. What was
read from it lives where it is used (the method config in `methodsRule`, the group labels in
`groupLabels`).

The public methods keep their signatures. `Subscribe`, `GetUpstreamState`,
`GetCurrentHeadHeight` and `PredictLowerBound` read through the pipeline. `UpdateLowerBound`,
`UpdateHeadLag` (still clamping a negative lag to 0) and `BanMethod` emit through it.
`UpdateHead`, `UpdateBlock` and `GetConnector` are unchanged.

`NewGenericUpstreamWithParams` takes one struct:

```go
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
```

A nil `Processors` means an empty aggregator, and a nil `Config` must still construct, both as
today. `NewGenericUpstream` and `NewGenericUpstreamWithParams` end in one private function that
assembles the struct. Tests that must feed a raw state event into the loop do it through a
method defined in an `export_test.go` of package `upstreams`.

## What an observer sees differently

| # | Today | After | Agreed |
|---|-------|-------|--------|
| 1 | The first event of a freshly started upstream is `StateUpstreamEvent` | It is `ValidUpstreamEvent` with the state snapshot. The chain supervisor, the only consumer, handles both alike for a new upstream | Yes |
| 2 | While the upstream is out, most updates are computed and thrown away, while the loop's memory is still updated | The state is stored. Nothing is published until the upstream is admitted again, and the snapshot published then carries the updates | Yes |
| 3 | Processors stop some time after `RemoveUpstreamEvent` is published, when the supervisor reaches its callback | They stop just before it is published | Follows from the design |
| 4 | When an upstream is removed by a config reload, its processors stop at deregistration, before the removal grace | They stop with `Stop()`, after the grace | Yes |
| 5 | A returning upstream whose last probe verdict was `Syncing` gets its head started, then paused by the next verdict | On a chain that pauses its head, the head stays paused until a verdict that is not `Syncing` | Follows from the design |
| 6 | A first settings verdict of "unknown" publishes the upstream with no processor running | The upstream waits for a real verdict with the settings validator running. No settings validator returns "unknown" today | Follows from the design |
| 7 | A probe verdict is combined with the newest stored lag | It is combined with the lag of the last lag event the loop processed | Follows from the design |
| 8 | A probe verdict that arrives while the upstream is out is ignored | It is remembered and applied to the stored state, like every other event (see 2) | Follows from 2 |

Kept exactly as today:

- A fatal settings verdict at start means the upstream does not start.
- How every event changes the state while the upstream is admitted, including all
  deduplication. The logic of `Block`, `Labels`, `Caps` and `LowerBound` moves from the events
  into handlers without change.
- The order in which the method set is composed.
- The start order of processors, and the settings validator's first tick one validation interval
  after start.
- The aggregator, every processor, the chain supervisor, and every published event type.

## Testing

New, as plain function calls with no goroutine:

- **`availabilityRule`:** a probe verdict changes the status; a repeated verdict changes nothing;
  a lag over the threshold turns `Available` into `Syncing` and back; a lag never upgrades
  `Unavailable`; a zero threshold disables the lag part.
- **`methodsRule`:** ban, repeated ban, ban of a force-enabled method (method and group level),
  the requested unban delay, unban, unban of a method that is not banned, an unsupported set, a
  repeated set, an unban that does not restore an unsupported method, config enable winning over
  both.
- **Handlers without memory:** the cases `protocol/upstream_state_events_test.go` covers today
  for `Same` and `ProcessEvent`, moved to the handlers; a head is always a change and is
  announced as `HeadUpstreamEvent`.
- **The table:** one test goes through every state event type of package `protocol` except the
  two admission events and checks that the real table has exactly one line for it.
- **Reducer, with stub handlers:** only the handler of the event runs and its change is returned
  as it is; the reducer stops at the first handler that takes the event; an event nothing
  matches changes nothing.
- **Reducer, with the real table:** admit and remove, each ignored when repeated; a change while
  admitted is published; a change while out is stored and not published; the snapshot published
  on return carries what changed while out; the run conditions are admission plus what reporters
  add.
- **Processor requirements:** for each set of conditions, which processors of a real aggregator filled with stub
  processors are running, on a chain that pauses its head and on one that does not.

Kept in `upstream_test.go`, adapted: start without processors, start with a fatal verdict
(connectors released, not running), start with a non-fatal error (nothing published until
valid), stop and its teardown running once, one event travelling through the loop to a
subscriber, the head being paused and resumed by probe verdicts, method detection narrowing the
method set end to end, the delegation of `UpdateHead` and `UpdateBlock`.

Removed: the test of the head being started by the supervisor behind the loop's back, which
cannot happen any more; the tests of `InitUpstreamStateEvent`. `protocol/upstream_state_events_test.go`
is emptied by the move above and deleted.

`make lint` and `make test` must pass. The Hardhat e2e suites need a key the session does not
have; they are run by the maintainer.

## What this makes easy next

Not part of this work, listed to check the design against it.

| Change | Where it lands |
|--------|----------------|
| An admission round before an upstream is published | One place in the loop, where a valid verdict meets an upstream that is out. Its results go in as ordinary `Status`, `Labels` and `UnsupportedMethods` events, which are stored because the gate only holds back publishing |
| Reset of a returning upstream | Each rule clears its own memory |
| A third input to the status | `availabilityRule`, and a table line if it arrives as a new event |
| A new rule over several facts | A new rule type with a handler method per event, and its lines in the table. If it needs an event that already has a handler, that handler calls it, or merging of two handlers is added to the reducer then |
| Stopping a processor under a new condition | One new named condition, reported by its owner, and one changed line of the processor requirements |
| A change to how bans expire | `methodsRule`, through `later` |
| A new observed fact | The event, a handler function, a line in the table, a line in the processor requirements, and the aggregator-side work as today |

## Left to the builder

- The order of work, as long as the code compiles and the tests pass after each step.
- Constructors and helper names of the new types, and how the test constructor tolerates a nil
  `Config`.
- Whether stopping processors in the order of the requirements list (the head first) differs observably from
  today's `PartialStop` order. If a processor turns out to depend on the stop order, raise it
  before working around it.
- Updating comments that describe the removed callback, including the aggregator's doc comment
  about being driven from two goroutines. That comment is the only edit allowed in the
  aggregator's file.
