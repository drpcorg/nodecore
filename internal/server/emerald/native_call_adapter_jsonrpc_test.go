package emerald

import (
	"testing"

	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/public/pkg/dshackle"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJsonRpcNativeCallAdapterEmptyParams(t *testing.T) {
	tests := []struct {
		name    string
		chain   string
		method  string
		payload []byte
		params  string
	}{
		{"stellar without params", "stellar", "getHealth", nil, `"params":{}`},
		{"stellar-testnet without params", "stellar-testnet", "getNetwork", []byte{}, `"params":{}`},
		{"stellar keeps the client params", "stellar", "getLedgers", []byte(`{"startLedger":1}`), `"params":{"startLedger":1}`},
		{"ethereum without params", "ethereum", "eth_blockNumber", nil, `"params":[]`},
		{"solana without params", "solana", "getSlot", nil, `"params":[]`},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			chain := chains.GetChain(test.chain)
			require.NotNil(t, chain)
			item := &dshackle.NativeCallItem{
				Id:     1,
				Method: test.method,
				Data:   &dshackle.NativeCallItem_Payload{Payload: test.payload},
			}

			request, errItem := jsonRpcNativeCallAdapter{}.BuildRequest(chain, item, nil, 0)
			require.Nil(t, errItem)
			body, err := request.Body()
			require.NoError(t, err)

			assert.Contains(t, string(body), test.params)
		})
	}
}
