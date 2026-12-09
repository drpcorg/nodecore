package upstreams

import (
	"context"
	"fmt"
	"time"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams/event_processors"
	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/nodecore/pkg/utils"
	"github.com/rs/zerolog/log"
)

// upstreamStatePipeline is the one path an upstream's state changes through. Events come
// in through emit, the loop gives them to the reducer one at a time, and whatever the
// reducer decides is stored and announced to subscribers. The loop is also the only place
// that starts and stops the upstream's processors.
type upstreamStatePipeline struct {
	upstreamId string
	chain      chains.Chain

	events chan protocol.AbstractUpstreamStateEvent
	// initial is the state the upstream is built with, and the one it goes back to every
	// time it is admitted. The handlers copy before they write, so it is never changed.
	initial protocol.UpstreamState
	current *utils.Atomic[protocol.UpstreamState]
	subs    *utils.SubscriptionManager[protocol.UpstreamEvent]
	reducer *upstreamStateReducer

	aggregator   *event_processors.UpstreamProcessorAggregator
	requirements []processorRequirement
	// admissionRound: the upstream's health, labels and methods are checked once before it
	// is admitted (provider mode)
	admissionRound bool
}

// newUpstreamStatePipeline also makes the pipeline the emitter of the aggregator's
// processors.
func newUpstreamStatePipeline(
	upstreamId string,
	chain chains.Chain,
	initial protocol.UpstreamState,
	reducer *upstreamStateReducer,
	aggregator *event_processors.UpstreamProcessorAggregator,
	requirements []processorRequirement,
	admissionRound bool,
) *upstreamStatePipeline {
	current := utils.NewAtomic[protocol.UpstreamState]()
	current.Store(initial)

	pipeline := &upstreamStatePipeline{
		upstreamId:     upstreamId,
		chain:          chain,
		events:         make(chan protocol.AbstractUpstreamStateEvent, 1000),
		initial:        initial,
		current:        current,
		subs:           utils.NewSubscriptionManager[protocol.UpstreamEvent](fmt.Sprintf("%s_upstream", upstreamId)),
		reducer:        reducer,
		aggregator:     aggregator,
		requirements:   requirements,
		admissionRound: admissionRound,
	}
	aggregator.SetEmitter(pipeline.emit)
	return pipeline
}

func (p *upstreamStatePipeline) emit(event protocol.AbstractUpstreamStateEvent) {
	p.events <- event
}

// run is the state loop. It handles one event to the end before it reads the next, and it
// drives the processors before it publishes: whatever just-started processors emit waits in
// the channel, so subscribers see "admitted" before the first state update and "removed"
// after the last one.
//
// The event that admits the upstream is prepared first (see prepareAdmission): everything that
// remembers the node forgets it, and in provider mode the admission round fills the state.
//
// Once the context is cancelled the loop acts on nothing more, so it starts no processor
// after the upstream's teardown has stopped them.
func (p *upstreamStatePipeline) run(ctx context.Context) {
	defer func() {
		log.Info().Msgf("stopping upstream '%s' event processing", p.upstreamId)
	}()
	if ctx.Err() != nil {
		return
	}

	held := p.reducer.conditions()
	runProcessors(p.aggregator, p.requirements, held)

	for {
		select {
		case <-ctx.Done():
			return
		case event := <-p.events:
			// with both cases ready select picks at random, so an event can be read after
			// the cancellation
			if ctx.Err() != nil {
				return
			}
			if p.admits(event) {
				p.prepareAdmission(ctx)
				// a Stop during the admission round cancels it
				if ctx.Err() != nil {
					return
				}
			}
			next := p.reducer.apply(p.current.Load(), event)

			if now := p.reducer.conditions(); now != held {
				held = now
				log.Info().Msgf("upstream '%s' run conditions changed, now holding: %s", p.upstreamId, held)
				runProcessors(p.aggregator, p.requirements, held)
			}
			for _, delayed := range next.later {
				time.AfterFunc(delayed.after, func() {
					p.emit(delayed.event)
				})
			}
			if next.changed {
				p.current.Store(next.state)
			}
			if next.publish != nil {
				p.subs.Publish(protocol.UpstreamEvent{Id: p.upstreamId, Chain: p.chain, EventType: next.publish})
			}
		}
	}
}

func (p *upstreamStatePipeline) state() protocol.UpstreamState {
	return p.current.Load()
}

func (p *upstreamStatePipeline) subscribe(name string) *utils.Subscription[protocol.UpstreamEvent] {
	return p.subs.Subscribe(name)
}

// stopProcessors stops every processor, whatever holds. It is for the upstream's
// teardown only.
func (p *upstreamStatePipeline) stopProcessors() {
	stopProcessors(p.aggregator, p.requirements)
}
