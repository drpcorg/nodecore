package flow

import (
	"testing"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/stretchr/testify/assert"
)

func TestTruncatesLogs(t *testing.T) {
	memo := `{"transaction":{"message":{"instructions":[{"parsed":"Log truncated","program":"spl-memo"}]}},"meta":{"logMessages":["Program log: Memo (len 13): \"Log truncated\""]}}`
	truncated := `{"meta":{"logMessages":["Program log: a","Log truncated","Program log: b"]}}`
	full := `{"meta":{"logMessages":["Program log: a"]}}`

	cases := []struct {
		name   string
		method string
		result string
		want   bool
	}{
		{"tx truncated", "getTransaction", truncated, true},
		{"tx full", "getTransaction", full, false},
		{"tx jsonParsed memo", "getTransaction", memo, false},
		{"tx not found", "getTransaction", `null`, false},
		{"block second tx truncated", "getBlock", `{"transactions":[` + full + `,` + truncated + `]}`, true},
		{"block jsonParsed memo", "getBlock", `{"transactions":[` + memo + `]}`, false},
		{"block without transactions", "getBlock", `{"signatures":["Log truncated"]}`, false},
		{"other method", "getSlot", truncated, false},
	}
	for _, c := range cases {
		response := protocol.NewSimpleHttpUpstreamResponse("1", []byte(c.result), protocol.JsonRpc)
		assert.Equal(t, c.want, truncatesLogs("solana", c.method, response), c.name)
	}
}
