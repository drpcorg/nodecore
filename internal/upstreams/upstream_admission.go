package upstreams

import (
	"context"
	"time"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams/event_processors"
	"github.com/rs/zerolog/log"
)

// prepareAdmission runs right before the event that admits the upstream, on its first start
// and on every return, so both go the same way.
//
// First the rules, the processors that are a utils.Resetter and the stored state forget the
// node. A node that comes back may have been re-synced or replaced, and what was learned
// about the one that was removed would keep its lower blocks and bounds out. Not every memory
// is a Resetter: what a detector knows about the node's software can outlive a return. This
// is done here and not at the removal, because the state keeps changing while the upstream
// is out.
//
// Then the admission round: the health, labels and methods checks that are enabled for the
// upstream run once and their results go through the ordinary handlers. The upstream is
// still out, so nothing is published; the admission that follows publishes the filled state.
// With none of the checks enabled the round returns at once.
//
// The loop reads no other event meanwhile. A fatal verdict or another Valid that arrives
// during the round waits in the channel and is handled after the admission, through the
// ordinary paths. A Stop cancels the context: the checks abort and their results are dropped.
func (p *upstreamStatePipeline) prepareAdmission(ctx context.Context) {
	p.reducer.reset()
	p.aggregator.Reset()
	p.current.Store(p.initial)

	log.Info().Msgf("upstream '%s' admission round started", p.upstreamId)
	started := time.Now()
	results := p.aggregator.RunAdmissionRound(ctx)
	if ctx.Err() != nil {
		return
	}
	for _, result := range results {
		if change := p.reducer.apply(p.current.Load(), result); change.changed {
			p.current.Store(change.state)
		}
	}
	log.Info().Msgf("upstream '%s' admission round finished in %s", p.upstreamId, time.Since(started))
}

// admits says whether the event is the one that admits the upstream: a Valid for an upstream
// that is out. The settings validator repeats Valid on every tick, and those change nothing.
func (p *upstreamStatePipeline) admits(event protocol.AbstractUpstreamStateEvent) bool {
	_, valid := event.(*protocol.ValidUpstreamStateEvent)
	return valid && !p.reducer.admitted
}

// startingStatus is the status an upstream has before its health is checked for the first
// time: Unavailable until the admission round says otherwise. Without a health validator
// nothing could ever move the upstream out of Unavailable, so it is Available then.
func startingStatus(aggregator *event_processors.UpstreamProcessorAggregator) protocol.AvailabilityStatus {
	if aggregator.IsHealthProcessorDisabled() {
		return protocol.Available
	}
	return protocol.Unavailable
}
