package upstreams

import (
	"strings"

	"github.com/drpcorg/nodecore/internal/upstreams/event_processors"
)

// runConditions is a set of things that are true about the upstream right now. They are
// what decides which processors run: each processor has a requirement that names the
// conditions it needs, and it runs while all of them hold.
//
// The set is never updated in place. After every event the state loop asks who knows a
// condition whether it holds, and compares the answer with the previous one; the
// processors are touched only when it differs. A condition nobody reports does not hold.
type runConditions uint8

const (
	// admittedCondition: the upstream is published to its chain
	admittedCondition runConditions = 1 << iota
	// syncedCondition: the health probes do not say the node is syncing. It is about the
	// probes' verdict and not about the published status: that one also turns Syncing when
	// a node is merely behind on blocks, and the head must keep running then.
	syncedCondition
)

var runConditionNames = []struct {
	condition runConditions
	name      string
}{
	{admittedCondition, "admitted"},
	{syncedCondition, "synced"},
}

// conditionReporter knows whether some run conditions hold.
type conditionReporter interface {
	// conditions returns the ones that hold now, out of those the reporter knows about
	conditions() runConditions
}

// processorRequirement is one processor and the conditions it needs in order to run.
type processorRequirement struct {
	processorType event_processors.EventProcessorType
	// needed: the processor runs while all of these hold
	needed runConditions
}

func (c runConditions) String() string {
	names := make([]string, 0, len(runConditionNames))
	for _, named := range runConditionNames {
		if c.has(named.condition) {
			names = append(names, named.name)
		}
	}
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// newProcessorRequirements says what each processor needs in order to run. The order of
// the list is the order the processors are started in.
func newProcessorRequirements(pauseHeadWhileSyncing bool) []processorRequirement {
	headNeeds := needs(admittedCondition)
	if pauseHeadWhileSyncing {
		headNeeds = needs(admittedCondition, syncedCondition)
	}
	return []processorRequirement{
		// for the whole life of the upstream: it is what admits the upstream
		{event_processors.SettingsValidatorProcessorType, needs()},
		{event_processors.HeadEventProcessorType, headNeeds},
		{event_processors.BlockEventProcessorType, needs(admittedCondition)},
		{event_processors.HealthValidatorProcessorType, needs(admittedCondition)},
		{event_processors.LowerBoundEventProcessorType, needs(admittedCondition)},
		{event_processors.LabelsProcessorType, needs(admittedCondition)},
		{event_processors.CapEventProcessorType, needs(admittedCondition)},
		{event_processors.MethodsEventProcessorType, needs(admittedCondition)},
	}
}

// runProcessors starts and stops processors so that they match the conditions that hold.
// Starting a running processor and stopping a stopped one are no-ops, so every entry is
// applied. Only the upstream's state loop calls it.
func runProcessors(aggregator *event_processors.UpstreamProcessorAggregator, requirements []processorRequirement, held runConditions) {
	for _, entry := range requirements {
		if held.has(entry.needed) {
			aggregator.StartProcessor(entry.processorType)
		} else {
			aggregator.StopProcessor(entry.processorType)
		}
	}
}

// stopProcessors stops every processor that has a requirement, whatever holds.
func stopProcessors(aggregator *event_processors.UpstreamProcessorAggregator, requirements []processorRequirement) {
	for _, entry := range requirements {
		aggregator.StopProcessor(entry.processorType)
	}
}

// needs puts conditions together: all of them must hold. Without arguments it is the
// empty set, which always holds.
func needs(conditions ...runConditions) runConditions {
	all := runConditions(0)
	for _, condition := range conditions {
		all |= condition
	}
	return all
}

// has says whether all the needed conditions are in the set.
func (c runConditions) has(needed runConditions) bool {
	return c&needed == needed
}
