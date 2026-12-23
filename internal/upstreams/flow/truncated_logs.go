package flow

import (
	"github.com/bytedance/sonic"
	"github.com/bytedance/sonic/ast"
	"github.com/drpcorg/nodecore/internal/protocol"
)

// truncatedLogLine is the line a Solana node writes into meta.logMessages where
// it cut the logs. Only that field is read: the same text elsewhere, such as a
// jsonParsed memo instruction, is user data.
const truncatedLogLine = "Log truncated"

func truncatesLogs(specName, method string, response protocol.ResponseHolder) bool {
	if specName != "solana" || response.HasError() || response.HasStream() {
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
