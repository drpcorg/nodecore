package protocol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"

	mapset "github.com/deckarep/golang-set/v2"
	"github.com/drpcorg/nodecore/internal/ratelimiter"
	"github.com/drpcorg/nodecore/internal/upstreams/methods"
	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/nodecore/pkg/errors_config"
	"github.com/drpcorg/nodecore/pkg/utils"
	specs "github.com/drpcorg/public/pkg/methods"
)

type ResponseReceivedHook interface {
	OnResponseReceived(ctx context.Context, request RequestHolder, respWrapper *ResponseHolderWrapper)
}

type SubscribeConnectorState int

const (
	WsDisconnected SubscribeConnectorState = iota
	WsConnected
)

type ResultType int

const (
	ResultOk ResultType = iota
	ResultOkWithError
	ResultPartialFailure
	ResultTotalFailure
	ResultStop
)

type ClientRetryableError struct {
	err error
}

func (e ClientRetryableError) Error() string {
	return e.err.Error()
}

func NewClientRetryableError(err error) *ClientRetryableError {
	return &ClientRetryableError{err: err}
}

type StopRetryErr struct {
}

func (s StopRetryErr) Error() string {
	return "no retry"
}

func GetResponseType(wrapper *ResponseHolderWrapper, err error) ResultType {
	if wrapper != nil {
		switch response := wrapper.Response.(type) {
		case *ReplyError:
			if response.ErrorKind == PartialFailure {
				return ResultPartialFailure
			} else {
				return ResultTotalFailure
			}
		case *GenericUpstreamResponse:
			if response.HasError() {
				return ResultOkWithError
			}
		}
	}
	if err != nil {
		if errors.Is(err, StopRetryErr{}) {
			return ResultStop
		}
		return ResultTotalFailure
	}
	return ResultOk
}

func IsRetryable(response ResponseHolder) bool {
	shouldRetry := false

	switch resp := response.(type) {
	case *GenericUpstreamResponse:
		// gRPC errors made the retryable/not-retryable call at construction
		// (closed code model); the message patterns are JSON-RPC vocabulary
		// and must not run against upstream gRPC status messages
		if IsGrpcErrorNotRetryable(response.GetError()) {
			return false
		}
		shouldRetry = response.HasError() && errors_config.IsRetryable(response.GetError().Message)
	case *ReplyError:
		shouldRetry = resp.ErrorKind == PartialFailure
	}

	return shouldRetry
}

func IsStream(method string) bool {
	// TODO: implement logic to determine if a method is streaming or not
	return method == "eth_getLogs" || method == "getProgramAccounts"
}

type ResponseErrorKind int

const (
	PartialFailure ResponseErrorKind = iota
	TotalFailure
)

type BlockType int

const (
	FinalizedBlock BlockType = iota
	SafeBlock
)

func (b BlockType) String() string {
	switch b {
	case FinalizedBlock:
		return "finalized"
	case SafeBlock:
		return "safe"
	default:
		panic(fmt.Sprintf("unknown blockType %d", b))
	}
}

type JsonRpcRequestBody struct {
	Id      json.RawMessage `json:"id"`
	Jsonrpc string          `json:"jsonrpc"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func newJsonRpcRequestBody(id json.RawMessage, method string, params json.RawMessage) *JsonRpcRequestBody {
	return &JsonRpcRequestBody{
		Id:      id,
		Method:  method,
		Params:  params,
		Jsonrpc: "2.0",
	}
}

// RequestParams carries the non-body components of a REST request as the
// proxy sees them. Headers and QueryParams use []string values so that
// repeated keys (e.g. "?ids=a&ids=b" or a header appearing twice) survive the
// round-trip - the upstream sees them just like the client sent them.
//
// PathParams holds the wildcard captures from the spec's URL template in path
// order. For HTTP requests they come out of PathMatcher; for gRPC NativeCall
// they come straight from the protobuf RestData.path_params field.
type RequestParams struct {
	Headers     map[string][]string
	QueryParams map[string][]string
	PathParams  []string
}

type RequestHolder interface {
	Id() string
	Method() string
	RequestParams() *RequestParams
	Body() ([]byte, error)
	ParseParams(ctx context.Context) specs.MethodParam
	RequestType() RequestType
	RequestHash() string
	SpecMethod() *specs.Method
	RequestObserver() *RequestObserver
	RequestOptions() *RequestOptions
	Selectors() []RequestSelector

	ModifyParams(ctx context.Context, newValue any)

	IsStream() bool
	IsSubscribe() bool
}

// RealIdHolder is a request that carries the client's own JSON-RPC id, as
// opposed to Id(), nodecore's internal tag. Only JSON-RPC requests have one;
// consumers that need it (quorum header checks, go-jsonrpc channel framing)
// type-assert for it.
type RealIdHolder interface {
	// RealId is the client's JSON-RPC id as text, string ids unquoted.
	RealId() string
}

type ResponseHolder interface {
	ResponseResult() []byte
	ResponseResultString() (string, error)
	ResponseCode() int
	GetError() *ResponseError
	EncodeResponse(realId []byte) io.Reader
	HasError() bool
	HasStream() bool
	// GetStreamHint returns the streaming hint located by the connector's
	// single-pass first-chunk analysis, or nil when the response carries no
	// hint (non-streaming, REST, errors, subscriptions). Only the gRPC
	// result-unwrap consumer uses it.
	GetStreamHint() StreamHint
	Id() string
}

// SubscriptionResponseHolder is a client-facing frame of a subscription or
// stream: an event carrying a payload, or the clean end of a bounded stream.
type SubscriptionResponseHolder interface {
	ResponseHolder
	// IsEnd reports the final frame of a stream that completed cleanly. It
	// carries no payload, only the trailers the upstream closed with.
	IsEnd() bool
}

type RequestBlockTag int

const (
	BlockTagLatest RequestBlockTag = iota
	BlockTagSafe
	BlockTagFinalized
)

// RequestSelector is a sealed protocol-neutral selector sum type. Keep concrete
// selector payloads separate so invalid field combinations (for example both a
// block tag and numeric height) cannot be represented by construction.
type RequestSelector interface {
	isRequestSelector()
	Key() string
}

type RequestAnySelector struct{}

func (RequestAnySelector) isRequestSelector() {}

type RequestLabelSelector struct {
	Name   string
	Values []string
}

func (RequestLabelSelector) isRequestSelector() {}

type RequestExistsSelector struct {
	Name string
}

func (RequestExistsSelector) isRequestSelector() {}

type RequestAndSelector struct {
	Children []RequestSelector
}

func (RequestAndSelector) isRequestSelector() {}

type RequestOrSelector struct {
	Children []RequestSelector
}

func (RequestOrSelector) isRequestSelector() {}

type RequestNotSelector struct {
	Child RequestSelector
}

func (RequestNotSelector) isRequestSelector() {}

type RequestHeightSelector struct {
	Height int64
}

func (RequestHeightSelector) isRequestSelector() {}

type RequestBlockTagSelector struct {
	Tag RequestBlockTag
}

func (RequestBlockTagSelector) isRequestSelector() {}

type RequestSlotHeightSelector struct {
	SlotHeight int64
}

func (RequestSlotHeightSelector) isRequestSelector() {}

type RequestLowerHeightSelector struct {
	Height         int64
	LowerBoundType LowerBoundType
	TimeOffset     int64
	HeightDelta    int64
}

func (RequestLowerHeightSelector) isRequestSelector() {}

// RequestVersionSelector admits an upstream whose client_version label is a
// semver within [Min, Max]; an empty bound is open. The dshackle client sends
// min and max as separate selectors, so a value normally carries only one.
type RequestVersionSelector struct {
	Min string
	Max string
}

func (RequestVersionSelector) isRequestSelector() {}

type RequestUnsupportedSelector struct {
	Reason string
}

func (RequestUnsupportedSelector) isRequestSelector() {}

// RequestGroupLabelSelector admits an upstream that carries at least one of
// Labels among its config group-labels. nodecore adds it either on behalf of
// an API key whose settings restrict its upstreams, or for a client that sent
// X-Nodecore-Group-Label.
type RequestGroupLabelSelector struct {
	Labels []string
	// FromRoutingHeader is set when the client asked for the group itself
	// (X-Nodecore-Group-Label) rather than an API key restricting it. Such a
	// request is not routed by label-balancing.
	FromRoutingHeader bool
}

func (RequestGroupLabelSelector) isRequestSelector() {}

// RequestUpstreamIdSelector admits an upstream whose config id is one of Ids.
// nodecore adds it for a client that sent X-Nodecore-Upstream-Id.
type RequestUpstreamIdSelector struct {
	Ids mapset.Set[string]
}

func (RequestUpstreamIdSelector) isRequestSelector() {}

// RequestUpstreamSelector admits exactly one upstream: the one whose state
// carries UpstreamKey. The key is opaque here; it is compared whole and never
// parsed.
type RequestUpstreamSelector struct {
	UpstreamKey string
}

func (RequestUpstreamSelector) isRequestSelector() {}

// SelectorAppender is implemented by request holders that accept selectors
// after construction. Callers adding a mandatory restriction must treat a
// holder that does not implement it as an error, never skip the restriction.
type SelectorAppender interface {
	AppendSelectors(selectors ...RequestSelector)
}

// SubResponse is one event of an upstream subscription/stream: a data
// notification (GetMessage), a terminal error (GetError), or a clean end of
// the stream (IsEnd - a bounded gRPC stream completing; it may carry trailers).
// Implementations are transport-specific; consumers use only these accessors.
// Producers must stamp every event with the originating upstream id
// (GetUpstreamId) - there is no setter, and consumers forward events as-is.
type SubResponse interface {
	GetMessage() []byte
	GetError() *ResponseError
	GetUpstreamId() string
	GetParsedEvent() ParsedEvent
	IsEnd() bool
}

type UpstreamSubscriptionResponse interface {
	ResponseChan() chan SubResponse
	OpId() string
}

type ResponseHolderWrapper struct {
	UpstreamId            string
	RequestId             string
	UpstreamNodeVersion   string
	FinalizationBlockType *BlockType
	FinalizationBlock     Block
	Response              ResponseHolder
}

type AvailabilityStatus int

const (
	Available AvailabilityStatus = iota + 1
	Immature
	Syncing
	Unavailable

	UnknownStatus = math.MaxInt
)

func (a AvailabilityStatus) String() string {
	switch a {
	case Available:
		return "AVAILABLE"
	case Unavailable:
		return "UNAVAILABLE"
	case UnknownStatus:
		return "UNKNOWN"
	case Syncing:
		return "SYNCING"
	case Immature:
		return "IMMATURE"
	}
	panic(fmt.Sprintf("unknown status %d", a))
}

// LagExceeds reports whether a head lag is large enough to matter. A
// non-positive threshold means "not configured" and disables the check, so an
// upstream is never downgraded on a chain that has no syncing threshold.
func LagExceeds(lag, syncingLag int64) bool {
	return syncingLag > 0 && lag > syncingLag
}

func StatusByLag(lag int64, avail AvailabilityStatus, syncingLag int64) AvailabilityStatus {
	if avail == Available && LagExceeds(lag, syncingLag) {
		return Syncing
	}
	return avail
}

type UpstreamEvent struct {
	Id        string
	Chain     chains.Chain
	EventType UpstreamEventType
}

type UpstreamEventType interface {
	eventData()
}

type StateUpstreamEvent struct {
	State *UpstreamState
}

func (u StateUpstreamEvent) eventData() {
}

type HeadUpstreamEvent struct {
	Status AvailabilityStatus
	Head   Block
}

func (h HeadUpstreamEvent) eventData() {}

type RemoveUpstreamEvent struct{}

func (r RemoveUpstreamEvent) eventData() {}

// ValidUpstreamEvent carries the upstream-state snapshot taken at the moment
// the settings validators declared the upstream healthy again. The chain
// supervisor uses it to re-register the upstream immediately; without the
// snapshot the re-add would have to wait for a later StateUpstreamEvent,
// which only fires when some sub-state actually changes.
type ValidUpstreamEvent struct {
	State *UpstreamState
}

func (r ValidUpstreamEvent) eventData() {}

type Cap int

const (
	// WsCap means the upstream has a live websocket connector (any chain). Used
	// to route node-backed subscriptions to a ws-capable upstream.
	WsCap Cap = iota
	// NewHeadsCap means the upstream's head is subscription-driven (its head
	// connector is a websocket), so newHeads can be synthesized locally from the
	// head stream. EVM-only.
	NewHeadsCap
	// LogsCap means NewHeadsCap holds and eth_getLogs is enabled, so logs can be
	// synthesized locally. EVM-only.
	LogsCap
	// PendingTxCap means the upstream has a live websocket connector usable for
	// eth_subscribe("newPendingTransactions"), so pending-tx subscriptions can be
	// aggregated locally. Governed by the cap pipeline: a live ws connector is enough
	// on most chains, but on chains with a pending-tx validator (e.g. BASE) it is also
	// gated on txpool_content showing a non-trivial mempool. The topics are EVM-only
	// but the cap is harmless elsewhere since only eth_subscribe clients request them.
	PendingTxCap
)

type UpstreamState struct {
	Status          AvailabilityStatus
	HeadData        Block
	UpstreamMethods methods.Methods
	Caps            mapset.Set[Cap]
	UpstreamIndex   string
	// UpstreamKey names the upstream for a client of the emerald API. Unlike
	// the index it depends on the config alone. It is set when the upstream is
	// created and never changes.
	UpstreamKey string

	RateLimiterBudget   *ratelimiter.RateLimitBudget
	AutoTuneRateLimiter *ratelimiter.UpstreamAutoTune

	BlockInfo       *BlockInfo
	LowerBoundsInfo *LowerBoundInfo
	Labels          *Labels
}

func DefaultUpstreamState(upstreamMethods methods.Methods, caps mapset.Set[Cap], upstreamIndex string, rt *ratelimiter.RateLimitBudget, autoTuneRateLimiter *ratelimiter.UpstreamAutoTune) UpstreamState {
	return UpstreamState{
		Status:              Available,
		UpstreamMethods:     upstreamMethods,
		BlockInfo:           NewBlockInfo(),
		LowerBoundsInfo:     NewLowerBoundInfo(),
		Labels:              NewLabels(),
		Caps:                caps,
		HeadData:            ZeroBlock{},
		UpstreamIndex:       upstreamIndex,
		RateLimiterBudget:   rt,
		AutoTuneRateLimiter: autoTuneRateLimiter,
	}
}

type Labels struct {
	labels *utils.CMap[string, string]
}

func NewLabels() *Labels {
	return &Labels{
		labels: utils.NewCMap[string, string](),
	}
}

func (l *Labels) GetLabel(label string) (string, bool) {
	return l.labels.Load(label)
}

func (l *Labels) AddLabel(key, value string) {
	l.labels.Store(key, value)
}

func (l *Labels) GetAllLabels() map[string]string {
	labels := make(map[string]string, 10)

	l.labels.Range(func(k, v string) bool {
		labels[k] = v
		return true
	})

	return labels
}

func (l *Labels) Copy() *Labels {
	newLabels := NewLabels()
	l.labels.Range(func(k, v string) bool {
		newLabels.AddLabel(k, v)
		return true
	})
	return newLabels
}
