package flow

import (
	"errors"
	"io"

	"github.com/bytedance/sonic"
	"github.com/bytedance/sonic/ast"
	"github.com/drpcorg/nodecore/internal/protocol"
)

// truncatedLogLine is the line a Solana node writes into meta.logMessages where
// it cut the logs. Only that field is read: the same text elsewhere, such as a
// jsonParsed memo instruction, is user data.
const truncatedLogLine = "Log truncated"

var errTruncatedLogs = errors.New("upstream truncates transaction logs")

func checksLogs(specName, method string) bool {
	return specName == "solana" && (method == "getTransaction" || method == "getBlock")
}

func truncatesLogs(specName, method string, response protocol.ResponseHolder) bool {
	if !checksLogs(specName, method) || response.HasError() || response.HasStream() {
		return false
	}
	result := response.ResponseResult()
	switch method {
	case "getTransaction":
		logs, err := sonic.Get(result, "meta", "logMessages")
		return err == nil && hasTruncatedLine(&logs)
	case "getBlock":
		txs, err := sonic.Get(result, "transactions")
		if err != nil {
			return false
		}
		truncated := false
		_ = txs.ForEach(func(_ ast.Sequence, tx *ast.Node) bool {
			truncated = hasTruncatedLine(tx.GetByPath("meta", "logMessages"))
			return !truncated
		})
		return truncated
	}
	return false
}

func hasTruncatedLine(logs *ast.Node) bool {
	truncated := false
	_ = logs.ForEach(func(_ ast.Sequence, line *ast.Node) bool {
		text, _ := line.String()
		truncated = text == truncatedLogLine
		return !truncated
	})
	return truncated
}

// watchStreamedLogs runs the truncatesLogs check on a streamed response as it
// passes: the bytes before the truncation line are already on their way to the
// client, so the stream ends with an error there and onTruncated bans the node.
func watchStreamedLogs(specName, method string, response protocol.ResponseHolder, onTruncated func()) {
	if !checksLogs(specName, method) || !response.HasStream() {
		return
	}
	if streamed, ok := response.(*protocol.GenericUpstreamResponse); ok {
		streamed.WrapStream(func(r io.Reader) io.Reader {
			return &truncatedLogsReader{src: r, onTruncated: onTruncated}
		})
	}
}

type truncatedLogsReader struct {
	src         io.Reader
	scan        logsScanner
	onTruncated func()
	err         error
}

func (r *truncatedLogsReader) Read(p []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	n, err := r.src.Read(p)
	if n > 0 && r.scan.write(p[:n]) {
		r.onTruncated()
		r.err = errTruncatedLogs
		return 0, r.err
	}
	return n, err
}

func (r *truncatedLogsReader) Close() error {
	if closer, ok := r.src.(io.Closer); ok {
		return closer.Close()
	}
	return nil
}

type keyKind uint8

const (
	keyOther keyKind = iota
	keyMeta
	keyLogMessages
)

type scanFrame struct {
	object bool
	owner  keyKind
}

// logsScanner walks JSON bytes chunk by chunk, keeping only the container
// stack and the last short key, and reports a string equal to truncatedLogLine
// in an array owned by "logMessages" inside an object owned by "meta": that is
// result.meta.logMessages for getTransaction and
// result.transactions[].meta.logMessages for getBlock.
type logsScanner struct {
	frames    []scanFrame
	expectKey bool
	lastKey   keyKind

	inString  bool
	escaped   bool
	strIsKey  bool
	strHadEsc bool
	strLen    int
	str       [len(truncatedLogLine)]byte
}

func (s *logsScanner) write(p []byte) bool {
	for _, c := range p {
		if s.inString {
			switch {
			case s.escaped:
				s.escaped = false
			case c == '\\':
				s.escaped = true
				s.strHadEsc = true
			case c == '"':
				s.inString = false
				if s.endString() {
					return true
				}
			default:
				if s.strLen < len(s.str) {
					s.str[s.strLen] = c
				}
				s.strLen++
			}
			continue
		}
		switch c {
		case '"':
			s.inString = true
			s.strIsKey = s.inObject() && s.expectKey
			s.strHadEsc = false
			s.strLen = 0
		case '{':
			s.frames = append(s.frames, scanFrame{object: true, owner: s.valueOwner()})
			s.expectKey = true
		case '[':
			s.frames = append(s.frames, scanFrame{owner: s.valueOwner()})
		case '}', ']':
			if len(s.frames) > 0 {
				s.frames = s.frames[:len(s.frames)-1]
			}
			s.expectKey = false
		case ':':
			s.expectKey = false
		case ',':
			s.expectKey = s.inObject()
		}
	}
	return false
}

func (s *logsScanner) inObject() bool {
	return len(s.frames) > 0 && s.frames[len(s.frames)-1].object
}

func (s *logsScanner) valueOwner() keyKind {
	if s.inObject() {
		return s.lastKey
	}
	return keyOther
}

func (s *logsScanner) endString() bool {
	text := s.str[:min(s.strLen, len(s.str))]
	if s.strIsKey {
		switch {
		case s.strHadEsc:
			s.lastKey = keyOther
		case string(text) == "meta" && s.strLen == len("meta"):
			s.lastKey = keyMeta
		case string(text) == "logMessages" && s.strLen == len("logMessages"):
			s.lastKey = keyLogMessages
		default:
			s.lastKey = keyOther
		}
		return false
	}
	n := len(s.frames)
	return n >= 2 &&
		!s.frames[n-1].object && s.frames[n-1].owner == keyLogMessages &&
		s.frames[n-2].object && s.frames[n-2].owner == keyMeta &&
		!s.strHadEsc && s.strLen == len(truncatedLogLine) && string(text) == truncatedLogLine
}
