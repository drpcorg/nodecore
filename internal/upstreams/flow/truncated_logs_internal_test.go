package flow

import (
	"io"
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

type chunkReader struct {
	data   []byte
	size   int
	closed bool
}

func (c *chunkReader) Read(p []byte) (int, error) {
	if len(c.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p[:min(len(p), c.size)], c.data)
	c.data = c.data[n:]
	return n, nil
}

func (c *chunkReader) Close() error {
	c.closed = true
	return nil
}

func TestWatchStreamedLogs(t *testing.T) {
	memo := `{"transaction":{"message":{"instructions":[{"parsed":"Log truncated","program":"spl-memo"}]}},"meta":{"logMessages":["Program log: Memo (len 13): \"Log truncated\""]}}`
	truncated := `{"meta":{"err":null,"logMessages":["Program log: a","Log truncated","Program log: b"]}}`
	full := `{"meta":{"logMessages":["Program log: \"quoted\" \\ back","Log truncated!"]}}`
	envelope := func(result string) string { return `{"jsonrpc":"2.0","result":` + result + `,"id":1}` }

	cases := []struct {
		name   string
		method string
		body   string
		want   bool
	}{
		{"tx truncated", "getTransaction", envelope(truncated), true},
		{"tx full", "getTransaction", envelope(full), false},
		{"tx jsonParsed memo", "getTransaction", envelope(memo), false},
		{"block second tx truncated", "getBlock", envelope(`{"blockhash":"x","transactions":[` + full + `,` + truncated + `]}`), true},
		{"block jsonParsed memo", "getBlock", envelope(`{"transactions":[` + memo + `,` + full + `]}`), false},
		{"block signatures", "getBlock", envelope(`{"signatures":["Log truncated"]}`), false},
		{"escaped line", "getTransaction", envelope(`{"meta":{"logMessages":["Log trunc\u0061ted"]}}`), false},
		{"logMessages outside meta", "getTransaction", envelope(`{"logMessages":["Log truncated"]}`), false},
		{"other method", "getSlot", envelope(truncated), false},
	}
	for _, c := range cases {
		for _, size := range []int{1, 2, 3, 7, 4096} {
			src := &chunkReader{data: []byte(c.body), size: size}
			response := protocol.NewHttpUpstreamResponseStream("1", src, protocol.JsonRpc)
			banned := 0
			watchStreamedLogs("solana", c.method, response, func() { banned++ })

			reader := response.EncodeResponse(nil)
			out, err := io.ReadAll(reader)
			if c.want {
				assert.ErrorIs(t, err, errTruncatedLogs, "%s / chunk %d", c.name, size)
				assert.Equal(t, 1, banned, "%s / chunk %d", c.name, size)
				assert.Less(t, len(out), len(c.body), "%s / chunk %d", c.name, size)
			} else {
				assert.NoError(t, err, "%s / chunk %d", c.name, size)
				assert.Equal(t, 0, banned, "%s / chunk %d", c.name, size)
				assert.Equal(t, c.body, string(out), "%s / chunk %d", c.name, size)
			}
			if closer, ok := reader.(io.Closer); ok {
				_ = closer.Close()
				assert.True(t, src.closed, "%s / chunk %d", c.name, size)
			}
		}
	}
}

func TestWatchStreamedLogsSkipsBufferedAndOtherChains(t *testing.T) {
	buffered := protocol.NewSimpleHttpUpstreamResponse("1", []byte(`{"meta":{"logMessages":["Log truncated"]}}`), protocol.JsonRpc)
	watchStreamedLogs("solana", "getTransaction", buffered, func() { t.Fatal("buffered response must go through truncatesLogs") })

	src := &chunkReader{data: []byte(`{"result":{"meta":{"logMessages":["Log truncated"]}}}`), size: 4096}
	streamed := protocol.NewHttpUpstreamResponseStream("1", src, protocol.JsonRpc)
	watchStreamedLogs("ethereum", "getTransaction", streamed, func() { t.Fatal("only solana is checked") })
	_, err := io.ReadAll(streamed.EncodeResponse(nil))
	assert.NoError(t, err)
}
