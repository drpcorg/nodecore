package flow

import (
	"bytes"
	"slices"

	"github.com/drpcorg/nodecore/internal/protocol"
)

var truncatedLogMarker = []byte(`"Log truncated"`)

var solanaLogMethods = []string{"getTransaction", "getBlock"}

func InspectsSolanaLogs(specName, method string) bool {
	return specName == "solana" && slices.Contains(solanaLogMethods, method)
}

func truncatesLogs(specName, method string, response protocol.ResponseHolder) bool {
	return InspectsSolanaLogs(specName, method) &&
		!response.HasError() &&
		!response.HasStream() &&
		bytes.Contains(response.ResponseResult(), truncatedLogMarker)
}
