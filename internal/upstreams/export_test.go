package upstreams

import "github.com/drpcorg/nodecore/internal/protocol"

// Emit feeds a raw state event into the upstream's loop.
func (u *GenericUpstream) Emit(event protocol.AbstractUpstreamStateEvent) {
	u.state.emit(event)
}
