package lower_bounds

import (
	"context"
	"slices"
	"time"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/pkg/utils"
	"github.com/samber/lo"
)

// manualBoundsPeriod is how often configured bounds are re-stamped, so predictions keep up.
const manualBoundsPeriod = 10 * time.Second

// ManualBound is a configured bound: Value itself, or head + Value (Value < 0) when Head is set.
type ManualBound struct {
	Value int64
	Head  bool
}

// HeadSource is the upstream's head; a zero height means it is not known yet.
type HeadSource interface {
	GetCurrentBlock() protocol.Block
}

// FixedBoundDetector reports a configured bound as is.
type FixedBoundDetector struct {
	boundType protocol.LowerBoundType
	bound     int64
}

func NewFixedBoundDetector(boundType protocol.LowerBoundType, bound int64) *FixedBoundDetector {
	return &FixedBoundDetector{boundType: boundType, bound: bound}
}

func (d *FixedBoundDetector) DetectLowerBound(context.Context, protocol.CurrentLowerBounds) ([]protocol.LowerBoundData, error) {
	bound := protocol.NewLowerBoundDataNow(d.bound, d.boundType)
	bound.Kind = protocol.LowerBoundFixed
	return []protocol.LowerBoundData{bound}, nil
}

func (d *FixedBoundDetector) SupportedTypes() []protocol.LowerBoundType {
	return []protocol.LowerBoundType{d.boundType}
}

func (d *FixedBoundDetector) Period() time.Duration {
	return manualBoundsPeriod
}

// HeadBoundDetector reports head + offset (offset < 0), using the slot for slot bounds.
type HeadBoundDetector struct {
	boundType protocol.LowerBoundType
	offset    int64
	head      HeadSource
}

func NewHeadBoundDetector(boundType protocol.LowerBoundType, offset int64, head HeadSource) *HeadBoundDetector {
	return &HeadBoundDetector{boundType: boundType, offset: offset, head: head}
}

func (d *HeadBoundDetector) DetectLowerBound(context.Context, protocol.CurrentLowerBounds) ([]protocol.LowerBoundData, error) {
	block := d.head.GetCurrentBlock()
	height := block.Height
	if d.boundType == protocol.SlotBound {
		height = block.Slot
	}
	if height == 0 {
		return nil, nil
	}
	// a window wider than the chain covers it all
	bound := protocol.NewLowerBoundDataNow(max(int64(height)+d.offset, 1), d.boundType)
	bound.Kind = protocol.LowerBoundHead
	return []protocol.LowerBoundData{bound}, nil
}

func (d *HeadBoundDetector) SupportedTypes() []protocol.LowerBoundType {
	return []protocol.LowerBoundType{d.boundType}
}

func (d *HeadBoundDetector) Period() time.Duration {
	return manualBoundsPeriod
}

// typeFilter narrows a detector to the types that are not configured.
type typeFilter struct {
	LowerBoundDetector
	types []protocol.LowerBoundType
}

func (f *typeFilter) SupportedTypes() []protocol.LowerBoundType {
	return f.types
}

// RetestedType is UnknownBound when the wrapped detector doesn't re-test or its type is configured.
func (f *typeFilter) RetestedType() protocol.LowerBoundType {
	if retesting, ok := f.LowerBoundDetector.(RetestingDetector); ok && slices.Contains(f.types, retesting.RetestedType()) {
		return retesting.RetestedType()
	}
	return protocol.UnknownBound
}

func (f *typeFilter) DetectLowerBound(ctx context.Context, current protocol.CurrentLowerBounds) ([]protocol.LowerBoundData, error) {
	// a configured bound is not the detector's own: it must not search from it
	bounds, err := f.LowerBoundDetector.DetectLowerBound(ctx, lo.PickByKeys(current, f.types))
	if err != nil {
		return nil, err
	}
	return lo.Filter(bounds, func(bound protocol.LowerBoundData, _ int) bool {
		return slices.Contains(f.types, bound.Type)
	}), nil
}

// Reset reaches the detector behind the filter, which may remember a bound.
func (f *typeFilter) Reset() {
	if resetter, ok := f.LowerBoundDetector.(utils.Resetter); ok {
		resetter.Reset()
	}
}

var _ LowerBoundDetector = (*FixedBoundDetector)(nil)
var _ LowerBoundDetector = (*HeadBoundDetector)(nil)
var _ LowerBoundDetector = (*typeFilter)(nil)
var _ utils.Resetter = (*typeFilter)(nil)
