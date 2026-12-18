package flow

import (
	"context"
	"fmt"

	"github.com/bytedance/sonic"
	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams/methods"
	"github.com/drpcorg/nodecore/pkg/chains"
	specs "github.com/drpcorg/public/pkg/methods"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"golang.org/x/crypto/sha3"
)

type LocalRequestProcessor struct {
	chain  chains.Chain
	subCtx SubCtx
}

var ResultTrue = []byte(`true`)

func (l *LocalRequestProcessor) ProcessRequest(
	_ context.Context,
	_ UpstreamStrategy,
	request protocol.RequestHolder,
) ProcessedResponse {
	method := request.SpecMethod()
	if !method.IsLocal() {
		return &UnaryResponse{processedServerError(request, fmt.Errorf("method '%s' is not local", request.Method()))}
	}
	if result, ok := method.LocalResult(); ok {
		return localResponse(request, result)
	}

	chain := chains.GetChain(l.chain.String())
	handler := methods.LocalHandler(method)
	switch handler {
	case specs.LocalHandlerChainId:
		return localResponse(request, fmt.Appendf(nil, `"%s"`, chain.ChainIdFor(chains.Ethereum)))
	case specs.LocalHandlerNetVersion:
		return localResponse(request, fmt.Appendf(nil, `"%s"`, chain.NetVersion))
	case specs.LocalHandlerWeb3Sha3:
		result, err := web3Sha3(request)
		if err != nil {
			return localReply(request, protocol.NewTotalFailure(request, protocol.InvalidParamsError(err.Error())))
		}
		return localResponse(request, result)
	}
	if handler != "" {
		// a handler nodecore lacks is never a websocket unsubscribe
		return noLocalHandler(request)
	}

	if l.subCtx != nil {
		body, _ := request.Body()
		node, err := sonic.Get(body, "params", 0)
		if err != nil {
			return &UnaryResponse{processedServerError(request, err)}
		}
		value, err := node.Raw()
		if err != nil {
			return &UnaryResponse{processedServerError(request, err)}
		}
		return l.subCtx.Unsubscribe(request, protocol.ResultAsString([]byte(value)))
	}
	return noLocalHandler(request)
}

func NewLocalRequestProcessor(chain chains.Chain, subCtx SubCtx) *LocalRequestProcessor {
	return &LocalRequestProcessor{chain: chain, subCtx: subCtx}
}

var _ RequestProcessor = (*LocalRequestProcessor)(nil)

func localResponse(request protocol.RequestHolder, result []byte) *UnaryResponse {
	return localReply(request, protocol.NewSimpleHttpUpstreamResponse(request.Id(), result, request.RequestType()))
}

func localReply(request protocol.RequestHolder, response protocol.ResponseHolder) *UnaryResponse {
	return &UnaryResponse{
		&protocol.ResponseHolderWrapper{
			UpstreamId: NoUpstream,
			RequestId:  request.Id(),
			Response:   response,
		},
	}
}

func noLocalHandler(request protocol.RequestHolder) *UnaryResponse {
	return localReply(request, protocol.NewTotalFailureFromErr(
		request.Id(),
		fmt.Errorf("there is no local handler for method '%s'", request.Method()),
		request.RequestType(),
	))
}

func web3Sha3(request protocol.RequestHolder) ([]byte, error) {
	body, err := request.Body()
	if err != nil {
		return nil, err
	}
	var call struct {
		Params []string `json:"params"`
	}
	if err := sonic.Unmarshal(body, &call); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	if len(call.Params) != 1 {
		return nil, fmt.Errorf("expect 1 arguments for web3_sha3")
	}
	data, err := hexutil.Decode(call.Params[0])
	if err != nil {
		return nil, fmt.Errorf("invalid argument 0: %w", err)
	}
	hash := sha3.NewLegacyKeccak256()
	hash.Write(data)
	return fmt.Appendf(nil, `"%s"`, hexutil.Encode(hash.Sum(nil))), nil
}

func processedServerError(request protocol.RequestHolder, cause error) *protocol.ResponseHolderWrapper {
	serverErr := protocol.ServerErrorWithCause(cause)
	return &protocol.ResponseHolderWrapper{
		UpstreamId: NoUpstream,
		RequestId:  request.Id(),
		Response:   protocol.NewTotalFailureFromErr(request.Id(), serverErr, request.RequestType()),
	}
}
