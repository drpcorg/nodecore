package upstreams

import (
	"testing"

	"github.com/drpcorg/nodecore/internal/upstreams/event_processors"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
)

func TestProcessorRequirementsRunProcessorsByConditions(t *testing.T) {
	settingsOnly := []event_processors.EventProcessorType{event_processors.SettingsValidatorProcessorType}
	withoutHead := lo.Without(allProcessors, event_processors.HeadEventProcessorType)
	tests := []struct {
		name      string
		pauseHead bool
		held      runConditions
		running   []event_processors.EventProcessorType
	}{
		{"nothing holds", false, needs(), settingsOnly},
		{"out and synced", true, needs(syncedCondition), settingsOnly},
		{"admitted and synced", true, needs(admittedCondition, syncedCondition), allProcessors},
		{"admitted and syncing, the chain pauses its head", true, needs(admittedCondition), withoutHead},
		{"admitted and syncing, the chain keeps its head", false, needs(admittedCondition), allProcessors},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			aggregator, stubs := newStubAggregator()
			runProcessors(aggregator, newProcessorRequirements(test.pauseHead), test.held)
			assert.Equal(t, test.running, runningProcessors(stubs))
		})
	}
}

func TestRunProcessorsStopsWhatNoLongerRuns(t *testing.T) {
	aggregator, stubs := newStubAggregator()
	requirements := newProcessorRequirements(true)

	runProcessors(aggregator, requirements, needs(admittedCondition, syncedCondition))
	runProcessors(aggregator, requirements, needs(admittedCondition))
	assert.Equal(t, int32(1), stubs[event_processors.HeadEventProcessorType].stops.Load())
	assert.Equal(t, int32(0), stubs[event_processors.BlockEventProcessorType].stops.Load())

	runProcessors(aggregator, requirements, needs())
	assert.Equal(t, []event_processors.EventProcessorType{event_processors.SettingsValidatorProcessorType}, runningProcessors(stubs))

	stopProcessors(aggregator, requirements)
	assert.Empty(t, runningProcessors(stubs))
}

func TestRunConditionsHoldOnlyWhenAllNeededOnesDo(t *testing.T) {
	both := needs(admittedCondition, syncedCondition)

	assert.True(t, both.has(needs(admittedCondition)))
	assert.True(t, both.has(both))
	assert.True(t, both.has(needs()), "needing nothing always holds")
	assert.True(t, needs().has(needs()))
	assert.False(t, needs(syncedCondition).has(needs(admittedCondition)))
	assert.False(t, needs(admittedCondition).has(both))
}

func TestRunConditionsAreNamedInLogs(t *testing.T) {
	assert.Equal(t, "none", needs().String())
	assert.Equal(t, "admitted", needs(admittedCondition).String())
	assert.Equal(t, "admitted, synced", needs(syncedCondition, admittedCondition).String())
}

func TestProcessorRequirementsKeepTheStartOrder(t *testing.T) {
	order := lo.Map(newProcessorRequirements(false), func(entry processorRequirement, _ int) event_processors.EventProcessorType {
		return entry.processorType
	})
	assert.Equal(t, []event_processors.EventProcessorType{
		event_processors.SettingsValidatorProcessorType, event_processors.HeadEventProcessorType,
		event_processors.BlockEventProcessorType, event_processors.HealthValidatorProcessorType,
		event_processors.LowerBoundEventProcessorType, event_processors.LabelsProcessorType,
		event_processors.CapEventProcessorType, event_processors.MethodsEventProcessorType,
	}, order)
}

func TestRunProcessorsToleratesAnEmptyAggregator(t *testing.T) {
	assert.NotPanics(t, func() {
		runProcessors(&event_processors.UpstreamProcessorAggregator{}, newProcessorRequirements(true), needs(admittedCondition, syncedCondition))
	})
}
