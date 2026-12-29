package eth_validations_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams/validations"
	"github.com/drpcorg/nodecore/internal/upstreams/validations/eth_validations"
	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/nodecore/pkg/test_utils/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

func TestEthLogIndexValidatorReturnsValidForGlobalIndexes(t *testing.T) {
	connector := newLogIndexConnectorMock([]protocol.ResponseHolder{
		jsonRpcResult(`"0x64"`),
		jsonRpcResult(`{"transactions":["0x1","0x2"]}`),
		jsonRpcResult(`{"logs":[{"logIndex":"0x0"},{"logIndex":"0x1"}]}`),
		jsonRpcResult(`{"logs":[{"logIndex":"0x2"}]}`),
	})
	validator := newLogIndexValidator(connector)

	assert.Equal(t, validations.Valid, validator.Validate(context.Background()))
	connector.AssertExpectations(t)
}

// Etherlink lists a full block's transactions in reverse; the hash list keeps the block order.
func TestEthLogIndexValidatorTakesOrderFromHashList(t *testing.T) {
	connector := mocks.NewConnectorMock()
	answer := func(method, params, result string) {
		connector.On("SendRequest", mock.Anything, mock.MatchedBy(func(r protocol.RequestHolder) bool {
			body, _ := r.Body()
			return r.Method() == method && strings.Contains(string(body), params)
		})).Return(jsonRpcResult(result)).Maybe()
	}
	answer("eth_blockNumber", "", `"0x64"`)
	answer("eth_getBlockByNumber", `"0x64",true`, `{"transactions":[{"hash":"0x2"},{"hash":"0x1"}]}`)
	answer("eth_getBlockByNumber", `"0x64",false`, `{"transactions":["0x1","0x2"]}`)
	answer("eth_getTransactionReceipt", `"0x1"`, `{"logs":[{"logIndex":"0x0"}]}`)
	answer("eth_getTransactionReceipt", `"0x2"`, `{"logs":[{"logIndex":"0x1"}]}`)

	assert.Equal(t, validations.Valid, newLogIndexValidator(connector).Validate(context.Background()))
}

func TestEthLogIndexValidatorReturnsFatalForPerTransactionReset(t *testing.T) {
	connector := newLogIndexConnectorMock([]protocol.ResponseHolder{
		jsonRpcResult(`"0x64"`),
		jsonRpcResult(`{"transactions":["0x1","0x2"]}`),
		jsonRpcResult(`{"logs":[{"logIndex":"0x0"},{"logIndex":"0x1"}]}`),
		jsonRpcResult(`{"logs":[{"logIndex":"0x0"}]}`),
	})
	validator := newLogIndexValidator(connector)

	assert.Equal(t, validations.FatalSettingError, validator.Validate(context.Background()))
	connector.AssertExpectations(t)
}

func TestEthLogIndexValidatorReturnsCachedResultBetweenChecks(t *testing.T) {
	connector := newLogIndexConnectorMock([]protocol.ResponseHolder{
		jsonRpcResult(`"0x64"`),
		jsonRpcResult(`{"transactions":["0x1","0x2"]}`),
		jsonRpcResult(`{"logs":[{"logIndex":"0x0"}]}`),
		jsonRpcResult(`{"logs":[{"logIndex":"0x0"}]}`),
	})
	validator := newLogIndexValidator(connector)

	assert.Equal(t, validations.FatalSettingError, validator.Validate(context.Background()))
	assert.Equal(t, validations.FatalSettingError, validator.Validate(context.Background()))
	connector.AssertExpectations(t)
}

func TestEthLogIndexValidatorKeepsLastResultOnReadError(t *testing.T) {
	connector := newLogIndexConnectorMock([]protocol.ResponseHolder{
		protocol.NewHttpUpstreamResponseWithError(protocol.ServerError()),
	})
	validator := newLogIndexValidator(connector)

	assert.Equal(t, validations.Valid, validator.Validate(context.Background()))
	connector.AssertExpectations(t)
}

func TestEthLogIndexValidatorReturnsFatalForSingleLogTransactionReset(t *testing.T) {
	connector := newLogIndexConnectorMock([]protocol.ResponseHolder{
		jsonRpcResult(`"0x64"`),
		jsonRpcResult(`{"transactions":["0x1","0x2"]}`),
		jsonRpcResult(`{"logs":[{"logIndex":"0x0"}]}`),
		jsonRpcResult(`{"logs":[{"logIndex":"0x0"}]}`),
	})
	validator := newLogIndexValidator(connector)

	assert.Equal(t, validations.FatalSettingError, validator.Validate(context.Background()))
	connector.AssertExpectations(t)
}

func TestEthLogIndexValidatorReturnsValidWhenTransactionsHaveNoLogs(t *testing.T) {
	connector := newLogIndexConnectorMock([]protocol.ResponseHolder{
		jsonRpcResult(`"0x64"`),
		jsonRpcResult(`{"transactions":["0x1","0x2"]}`),
		jsonRpcResult(`{"logs":[]}`),
		jsonRpcResult(`{"logs":[]}`),
	})
	validator := newLogIndexValidator(connector)

	assert.Equal(t, validations.Valid, validator.Validate(context.Background()))
	connector.AssertExpectations(t)
}

func TestEthLogIndexValidatorSearchesPreviousBlockWhenInsufficientTransactions(t *testing.T) {
	connector := newLogIndexConnectorMock([]protocol.ResponseHolder{
		jsonRpcResult(`"0x64"`),
		jsonRpcResult(`{"transactions":["0x1"]}`),
		jsonRpcResult(`{"transactions":["0x2","0x3"]}`),
		jsonRpcResult(`{"logs":[{"logIndex":"0x0"}]}`),
		jsonRpcResult(`{"logs":[{"logIndex":"0x1"}]}`),
	})
	validator := newLogIndexValidator(connector)

	assert.Equal(t, validations.Valid, validator.Validate(context.Background()))
	connector.AssertExpectations(t)
}

// Filecoin: logIndex also counts the built-in actor events that the Eth API does not return.
func TestEthLogIndexValidatorReturnsValidForGapsInGlobalIndexes(t *testing.T) {
	connector := newLogIndexConnectorMock([]protocol.ResponseHolder{
		jsonRpcResult(`"0x64"`),
		jsonRpcResult(`{"transactions":["0x1","0x2"]}`),
		jsonRpcResult(`{"logs":[{"logIndex":"0x5"},{"logIndex":"0x6"}]}`),
		jsonRpcResult(`{"logs":[{"logIndex":"0x9"},{"logIndex":"0xa"}]}`),
	})
	validator := newLogIndexValidator(connector)

	assert.Equal(t, validations.Valid, validator.Validate(context.Background()))
	connector.AssertExpectations(t)
}

func TestEthLogIndexValidatorSkipsNullReceipt(t *testing.T) {
	connector := newLogIndexConnectorMock([]protocol.ResponseHolder{
		jsonRpcResult(`"0x64"`),
		jsonRpcResult(`{"transactions":["0x1","0x2","0x3"]}`),
		jsonRpcResult(`null`),
		jsonRpcResult(`{"logs":[{"logIndex":"0x1"},{"logIndex":"0x2"}]}`),
		jsonRpcResult(`{"logs":[{"logIndex":"0x3"}]}`),
	})
	validator := newLogIndexValidator(connector)

	assert.Equal(t, validations.Valid, validator.Validate(context.Background()))
	connector.AssertExpectations(t)
}

func TestEthLogIndexValidatorValidatesAgainOnEleventhCall(t *testing.T) {
	connector := newLogIndexConnectorMock([]protocol.ResponseHolder{
		jsonRpcResult(`"0x64"`),
		jsonRpcResult(`{"transactions":["0x1","0x2"]}`),
		jsonRpcResult(`{"logs":[{"logIndex":"0x0"}]}`),
		jsonRpcResult(`{"logs":[{"logIndex":"0x1"}]}`),
		jsonRpcResult(`"0x65"`),
		jsonRpcResult(`{"transactions":["0x3","0x4"]}`),
		jsonRpcResult(`{"logs":[{"logIndex":"0x0"}]}`),
		jsonRpcResult(`{"logs":[{"logIndex":"0x1"}]}`),
	})
	validator := newLogIndexValidator(connector)

	assert.Equal(t, validations.Valid, validator.Validate(context.Background()))
	for i := 0; i < 9; i++ {
		assert.Equal(t, validations.Valid, validator.Validate(context.Background()))
	}
	assert.Equal(t, validations.Valid, validator.Validate(context.Background()))
	connector.AssertExpectations(t)
}

func TestEthLogIndexValidatorReturnsLastResultWhenCannotFindSuitableBlock(t *testing.T) {
	connector := newLogIndexConnectorMock([]protocol.ResponseHolder{
		jsonRpcResult(`"0x64"`),
		jsonRpcResult(`{"transactions":["0x1"]}`),
		jsonRpcResult(`{"transactions":["0x2"]}`),
		jsonRpcResult(`{"transactions":["0x3"]}`),
		jsonRpcResult(`{"transactions":["0x4"]}`),
		jsonRpcResult(`{"transactions":["0x5"]}`),
	})
	validator := newLogIndexValidator(connector)

	assert.Equal(t, validations.Valid, validator.Validate(context.Background()))
	connector.AssertExpectations(t)
}

func newLogIndexValidator(connector *mocks.ConnectorMock) *eth_validations.EthLogIndexValidator {
	return eth_validations.NewEthLogIndexValidator("upstream-1", connector, chains.GetChain("ethereum"), &chains.Options{InternalTimeout: time.Second})
}

func newLogIndexConnectorMock(responses []protocol.ResponseHolder) *mocks.ConnectorMock {
	connector := mocks.NewConnectorMock()
	for _, response := range responses {
		call := connector.On("SendRequest", mock.Anything, mock.Anything).Return(response).Once()
		if response.HasError() {
			call.Times(validations.RetryMaxAttempts)
		}
	}
	return connector
}

func jsonRpcResult(result string) protocol.ResponseHolder {
	return protocol.NewSimpleHttpUpstreamResponse("1", []byte(result), protocol.JsonRpc)
}
