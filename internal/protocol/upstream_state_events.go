package protocol

import (
	mapset "github.com/deckarep/golang-set/v2"
	"github.com/samber/lo"
)

// AbstractUpstreamStateEvent is something that happened to an upstream. It is data only:
// what it does to the state is decided by its handler in package upstreams.
type AbstractUpstreamStateEvent interface {
	upstreamStateEvent()
}

// StatusUpstreamStateEvent is the verdict of the health probes.
type StatusUpstreamStateEvent struct {
	Status AvailabilityStatus
}

// HeadLagUpstreamStateEvent says how many blocks the upstream's head is behind the chain's.
type HeadLagUpstreamStateEvent struct {
	Lag int64
}

// ValidUpstreamStateEvent says that the upstream's settings are valid: it may be published
// to its chain.
type ValidUpstreamStateEvent struct{}

// FatalErrorUpstreamStateEvent says that the upstream's settings are fatally invalid: it
// must be taken out of its chain.
type FatalErrorUpstreamStateEvent struct{}

type HeadUpstreamStateEvent struct {
	HeadData Block
}

type BlockUpstreamStateEvent struct {
	Block     Block
	BlockType BlockType
}

type LowerBoundUpstreamStateEvent struct {
	Data LowerBoundData
}

type LabelsUpstreamStateEvent struct {
	Labels lo.Tuple2[string, string]
}

// CapsUpstreamStateEvent replaces the upstream's capability set wholesale. Caps are
// produced by the per-chain cap pipeline (caps.CapProcessor aggregating CapDetectors),
// which already merges every detector's view into one set, so the event carries the
// full set rather than incremental add/remove.
type CapsUpstreamStateEvent struct {
	Caps mapset.Set[Cap]
}

type BanMethodUpstreamStateEvent struct {
	Method    string
	Permanent bool
}

type UnbanMethodUpstreamStateEvent struct {
	Method string
	// Generation tells which ban this unban belongs to: it lifts only a ban of the same
	// generation. Whoever arms the unban sets it.
	Generation uint64
}

// UnsupportedMethodsUpstreamStateEvent replaces the upstream's detected-unsupported set
// wholesale. Detection produces a whole-set view - the pipeline has already merged every
// detector's verdict - so this carries the full set rather than incremental
// strip/restore. It is deliberately not BanMethodUpstreamStateEvent: a ban expires after
// Methods.BanDuration, whereas a method the node was never built with must stay gone
// until detection itself says otherwise.
type UnsupportedMethodsUpstreamStateEvent struct {
	Methods mapset.Set[string]
}

func (s *StatusUpstreamStateEvent) upstreamStateEvent()             {}
func (h *HeadLagUpstreamStateEvent) upstreamStateEvent()            {}
func (v *ValidUpstreamStateEvent) upstreamStateEvent()              {}
func (f *FatalErrorUpstreamStateEvent) upstreamStateEvent()         {}
func (h *HeadUpstreamStateEvent) upstreamStateEvent()               {}
func (b *BlockUpstreamStateEvent) upstreamStateEvent()              {}
func (l *LowerBoundUpstreamStateEvent) upstreamStateEvent()         {}
func (l *LabelsUpstreamStateEvent) upstreamStateEvent()             {}
func (c *CapsUpstreamStateEvent) upstreamStateEvent()               {}
func (b *BanMethodUpstreamStateEvent) upstreamStateEvent()          {}
func (u *UnbanMethodUpstreamStateEvent) upstreamStateEvent()        {}
func (u *UnsupportedMethodsUpstreamStateEvent) upstreamStateEvent() {}

var _ AbstractUpstreamStateEvent = (*LabelsUpstreamStateEvent)(nil)
var _ AbstractUpstreamStateEvent = (*CapsUpstreamStateEvent)(nil)
var _ AbstractUpstreamStateEvent = (*UnsupportedMethodsUpstreamStateEvent)(nil)
var _ AbstractUpstreamStateEvent = (*UnbanMethodUpstreamStateEvent)(nil)
var _ AbstractUpstreamStateEvent = (*BanMethodUpstreamStateEvent)(nil)
var _ AbstractUpstreamStateEvent = (*BlockUpstreamStateEvent)(nil)
var _ AbstractUpstreamStateEvent = (*HeadUpstreamStateEvent)(nil)
var _ AbstractUpstreamStateEvent = (*ValidUpstreamStateEvent)(nil)
var _ AbstractUpstreamStateEvent = (*FatalErrorUpstreamStateEvent)(nil)
var _ AbstractUpstreamStateEvent = (*StatusUpstreamStateEvent)(nil)
var _ AbstractUpstreamStateEvent = (*HeadLagUpstreamStateEvent)(nil)
var _ AbstractUpstreamStateEvent = (*LowerBoundUpstreamStateEvent)(nil)
