package protocol

import (
	"fmt"
	"strings"
	"time"
)

type LowerBoundType int

const (
	UnknownBound LowerBoundType = iota + 1
	SlotBound
	StateBound
	ReceiptsBound
	TxBound
	BlockBound
	LogsBound
	TraceBound
	ProofBound
	EpochBound
	BlobBound
)

func (t LowerBoundType) String() string {
	switch t {
	case SlotBound:
		return "SLOT"
	case UnknownBound:
		return "UNKNOWN"
	case StateBound:
		return "STATE"
	case ReceiptsBound:
		return "RECEIPTS"
	case TxBound:
		return "TX"
	case BlockBound:
		return "BLOCK"
	case LogsBound:
		return "LOGS"
	case TraceBound:
		return "TRACE"
	case ProofBound:
		return "PROOF"
	case EpochBound:
		return "EPOCH"
	case BlobBound:
		return "BLOB"
	}
	panic(fmt.Sprintf("unknown lower bound type %d", t))
}

// ParseLowerBoundType maps a case-insensitive type name to its LowerBoundType.
// It never returns UnknownBound.
func ParseLowerBoundType(name string) (LowerBoundType, bool) {
	upper := strings.ToUpper(name)
	for t := SlotBound; t <= BlobBound; t++ {
		if t.String() == upper {
			return t, true
		}
	}
	return 0, false
}

// LowerBoundKind says where a bound comes from; it stays inside nodecore.
type LowerBoundKind int

const (
	LowerBoundDetected LowerBoundKind = iota
	// LowerBoundFixed is a configured number; it never moves.
	LowerBoundFixed
	// LowerBoundHead is configured as head - N; it follows the head.
	LowerBoundHead
	// LowerBoundLive comes from a failed request; the next detected bound replaces it.
	LowerBoundLive
)

type LowerBoundData struct {
	Bound     int64
	Timestamp int64
	Type      LowerBoundType
	Kind      LowerBoundKind
}

// CurrentLowerBounds are the bounds in use when a detection starts, by type. The lower-bound
// processor holds them and hands them to a detector, so a detector keeps none between cycles.
type CurrentLowerBounds map[LowerBoundType]LowerBoundData

// Bound is the bound in use of the type, 0 when there is none.
func (c CurrentLowerBounds) Bound(boundType LowerBoundType) int64 {
	return c[boundType].Bound
}

func NewLowerBoundData(bound, timestamp int64, boundType LowerBoundType) LowerBoundData {
	return LowerBoundData{
		Bound:     bound,
		Timestamp: timestamp,
		Type:      boundType,
	}
}

func NewLowerBoundDataNow(bound int64, boundType LowerBoundType) LowerBoundData {
	return LowerBoundData{
		Bound:     bound,
		Timestamp: time.Now().Unix(),
		Type:      boundType,
	}
}
