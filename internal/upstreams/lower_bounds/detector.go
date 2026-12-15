package lower_bounds

import (
	"context"
	"time"

	"github.com/drpcorg/nodecore/internal/protocol"
)

type LowerBoundDetector interface {
	// DetectLowerBound gets the bounds in use; a search starts from them instead of from its own memory.
	DetectLowerBound(ctx context.Context, current protocol.CurrentLowerBounds) ([]protocol.LowerBoundData, error)
	SupportedTypes() []protocol.LowerBoundType
	Period() time.Duration
}

// RetestingDetector re-tests the bound in use every cycle: its search splits there first, and a reported
// answer below it is searched instead of taken. So its results for RetestedType may lower the bound.
type RetestingDetector interface {
	RetestedType() protocol.LowerBoundType
}
