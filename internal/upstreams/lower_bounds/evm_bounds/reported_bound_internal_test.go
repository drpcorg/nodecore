package evm_bounds

import (
	"testing"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/stretchr/testify/assert"
)

func TestReportedAtOrAbove(t *testing.T) {
	results := []protocol.LowerBoundData{
		protocol.NewLowerBoundData(1000, 1, protocol.StateBound),
		protocol.NewLowerBoundData(1, 1, protocol.TraceBound),
	}
	assert.True(t, reportedAtOrAbove(results, protocol.StateBound, 0), "no re-test: taken")
	assert.True(t, reportedAtOrAbove(results, protocol.StateBound, 1000))
	assert.False(t, reportedAtOrAbove(results, protocol.StateBound, 5000), "below the bound in use: searched")
	assert.True(t, reportedAtOrAbove(results, protocol.ReceiptsBound, 5000), "no answer for the main type")
}
