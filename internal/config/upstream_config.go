package config

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	mapset "github.com/deckarep/golang-set/v2"
	"github.com/dop251/goja"
	"github.com/dop251/goja_nodejs/console"
	"github.com/dop251/goja_nodejs/require"
	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/public/pkg/methods"
	"github.com/evanw/esbuild/pkg/api"
	"github.com/samber/lo"
	"gopkg.in/yaml.v3"
)

type UpstreamConfig struct {
	Upstreams         []*Upstream               `yaml:"upstreams,omitempty"`
	ChainDefaults     map[string]*ChainDefaults `yaml:"chain-defaults,omitempty"`
	FailsafeConfig    *FailsafeConfig           `yaml:"failsafe-config,omitempty"`
	ScorePolicyConfig *ScorePolicyConfig        `yaml:"score-policy-config,omitempty"`
	IntegrityConfig   *IntegrityConfig          `yaml:"integrity,omitempty"`
	LabelBalancing    *LabelBalancingConfig     `yaml:"label-balancing,omitempty"`
	BalancingStrategy BalancingStrategy         `yaml:"balancing-strategy,omitempty"`
	Mode              UpstreamMode              `yaml:"mode,omitempty"`
	CompatibleClients *CompatibleClientsConfig  `yaml:"compatible-clients,omitempty"`
}

// BalancingStrategy selects how the generic (non-special-cased) request is
// routed to an upstream: rating-ordered selection or plain round-robin.
type BalancingStrategy string

const (
	RatingBalancingStrategy BalancingStrategy = "rating"
	BaseBalancingStrategy   BalancingStrategy = "base"
)

// validate accepts an empty value as "inherit/default" (resolved to rating by
// BalancingStrategyFor at read time), so it is only an error to specify an
// unknown non-empty value.
func (s BalancingStrategy) validate() error {
	switch s {
	case "", RatingBalancingStrategy, BaseBalancingStrategy:
		return nil
	default:
		return fmt.Errorf("invalid balancing strategy - '%s'", s)
	}
}

// BalancingStrategyFor resolves the effective balancing strategy for a chain:
// a per-chain chain-defaults override wins over the global default; if neither
// is set it defaults to rating.
func (u *UpstreamConfig) BalancingStrategyFor(chainName string) BalancingStrategy {
	if u.ChainDefaults != nil {
		if d, ok := u.ChainDefaults[chainName]; ok && d != nil && d.BalancingStrategy != "" {
			return d.BalancingStrategy
		}
	}
	return u.BalancingStrategy
}

// LabelBalancingFor resolves the effective label-balancing config for a chain:
// a per-chain override under chain-defaults wins over the global default; if
// neither is set it returns nil (rating-only balancing).
func (u *UpstreamConfig) LabelBalancingFor(chain string) *LabelBalancingConfig {
	if chainDefaults, ok := u.ChainDefaults[chain]; ok && chainDefaults.LabelBalancing != nil {
		return chainDefaults.LabelBalancing
	}
	return u.LabelBalancing
}

type UpstreamMode string

const (
	DefaultMode UpstreamMode = "default"
	StrictMode  UpstreamMode = "strict"
	// ProviderMode is the strict profile for an instance whose caller sets the deadline of
	// every call: an HTTP or gRPC connector that sets no response-timeout has none.
	ProviderMode UpstreamMode = "provider"
)

func (u UpstreamMode) Validate() error {
	switch u {
	case DefaultMode, StrictMode, ProviderMode:
	default:
		return fmt.Errorf("invalid upstream mode: %s", u)
	}
	return nil
}

// IsStrict reports whether the mode uses the strict profile. The provider mode does: it
// differs from strict only in the default response-timeout of the connectors.
func (u UpstreamMode) IsStrict() bool {
	return u == StrictMode || u == ProviderMode
}

// IsProvider reports whether a connector that sets no response-timeout gets none, so that
// the caller's deadline bounds a slow response.
func (u UpstreamMode) IsProvider() bool {
	return u == ProviderMode
}

func (u *UpstreamConfig) GetDispatchOptions(chainName string) DispatchOptions {
	defaultEnabled := u != nil && u.Mode.IsStrict()
	options := DispatchOptions{
		Broadcast:    new(defaultEnabled),
		MaximumValue: new(defaultEnabled),
		NotNull:      new(defaultEnabled),
	}
	if u == nil || u.ChainDefaults == nil {
		return options
	}
	defaults := u.ChainDefaults[chainName]
	if defaults == nil || defaults.Dispatch == nil {
		return options
	}
	if defaults.Dispatch.Broadcast != nil {
		options.Broadcast = defaults.Dispatch.Broadcast
	}
	if defaults.Dispatch.MaximumValue != nil {
		options.MaximumValue = defaults.Dispatch.MaximumValue
	}
	if defaults.Dispatch.NotNull != nil {
		options.NotNull = defaults.Dispatch.NotNull
	}
	return options
}

// HeadMode selects how a gRPC head connector tracks the head: a head
// subscription (the node pushes checkpoints/blocks) or polling. It is
// consulted only when the head connector is grpc; every other connector type
// implies its mode (websocket subscribes, json-rpc/rest/tendermint poll).
type HeadMode string

const (
	HeadModeSubscribe HeadMode = "subscribe"
	HeadModePoll      HeadMode = "poll"
)

type Upstream struct {
	Id                string                   `yaml:"id,omitempty"`
	ChainName         string                   `yaml:"chain,omitempty"`
	Connectors        []*ApiConnectorConfig    `yaml:"connectors,omitempty"`
	HeadConnector     string                   `yaml:"head-connector,omitempty"`
	HeadMode          HeadMode                 `yaml:"head-mode,omitempty"`
	PollInterval      time.Duration            `yaml:"poll-interval,omitempty"`
	Methods           *MethodsConfig           `yaml:"methods,omitempty"`
	FailsafeConfig    *FailsafeConfig          `yaml:"failsafe-config,omitempty"`
	Options           *chains.Options          `yaml:"options,omitempty"`
	RateLimitBudget   string                   `yaml:"rate-limit-budget,omitempty"`
	RateLimit         *RateLimiterConfig       `yaml:"rate-limit,omitempty"`
	RateLimitAutoTune *RateLimitAutoTuneConfig `yaml:"rate-limit-auto-tune,omitempty"`
	GroupLabels       []string                 `yaml:"group-labels,omitempty"`
	Labels            UpstreamLabels           `yaml:"labels,omitempty"`
	LowerBounds       UpstreamLowerBounds      `yaml:"lower-bounds,omitempty"`
	// HeadThrottle is resolved from the chain's defaults and the upstream mode in setDefaults;
	// it is never read from the upstream's own YAML.
	HeadThrottle *HeadThrottleConfig `yaml:"-"`
}

// hasGrpcLabel is published on every upstream configured with a gRPC-family connector
// (grpc or grpc-additional), so
// gRPC clients can select upstreams that serve gRPC methods with a label selector.
const hasGrpcLabel = "has_grpc"

// LowerBoundTypeNames are the keys accepted in an upstream's lower-bounds map;
// each is the lowercased protocol.LowerBoundType name.
var LowerBoundTypeNames = []string{"slot", "state", "receipts", "tx", "block", "logs", "trace", "proof", "epoch", "blob"}

// UpstreamLowerBounds maps a bound type name to a manually configured lower bound.
// A configured type is never detected.
type UpstreamLowerBounds map[string]LowerBoundSetting

// LowerBoundKind is how a configured bound is computed.
type LowerBoundKind string

const (
	// FixedLowerBound is a block number, published once.
	FixedLowerBound LowerBoundKind = "fixed"
	// HeadLowerBound is head + value (value < 0), republished as the head moves.
	HeadLowerBound LowerBoundKind = "head"
)

// LowerBoundSetting is one configured bound. A plain integer is a fixed bound;
// a mapping takes dshackle's form, {type: fixed|head, value: N}.
type LowerBoundSetting struct {
	Type  LowerBoundKind `yaml:"type"`
	Value int64          `yaml:"value"`
}

// FixedBound and HeadBound build settings of each kind.
func FixedBound(value int64) LowerBoundSetting {
	return LowerBoundSetting{Type: FixedLowerBound, Value: value}
}

func HeadBound(value int64) LowerBoundSetting {
	return LowerBoundSetting{Type: HeadLowerBound, Value: value}
}

func (s *LowerBoundSetting) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		var value int64
		if err := node.Decode(&value); err != nil {
			return err
		}
		*s = FixedBound(value)
		return nil
	}
	type plain LowerBoundSetting
	var decoded plain
	if err := node.Decode(&decoded); err != nil {
		return err
	}
	// dshackle configs spell the kind in either case (FIXED, head)
	decoded.Type = LowerBoundKind(strings.ToLower(string(decoded.Type)))
	*s = LowerBoundSetting(decoded)
	return nil
}

// MarshalYAML writes a fixed bound as a plain integer, the form older nodecores read.
func (s LowerBoundSetting) MarshalYAML() (any, error) {
	if s.Type == FixedLowerBound {
		return s.Value, nil
	}
	type plain LowerBoundSetting
	return plain(s), nil
}

// UpstreamLabels is a manual upstream label map. Label values are strings, but any
// YAML scalar is accepted and stored as its literal text, so `archive: false` and
// `archive: "false"` are equivalent - a plain map[string]string would reject the
// unquoted form. It is named UpstreamLabels rather than Labels because consumers
// import both this package and protocol, which has its own Labels type.
type UpstreamLabels map[string]string

// UnmarshalYAML decodes the mapping into yaml.Nodes and keeps each value's literal text.
// Decoding rather than walking node.Content buys yaml.v3's own diagnostics - a duplicate
// key is reported with both line numbers, which matters because errors raised here carry
// no upstream id - and makes merge keys (`<<: *shared`) work for free.
//
// An alias node is resolved by the decoder before this method is called, so `labels: *shared`
// arrives as a plain mapping. Alias *values* (`provider: *prov`) are not resolved, hence the
// explicit step below.
func (u *UpstreamLabels) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return errors.New("labels must be a mapping of label names to scalar values")
	}
	var raw map[string]yaml.Node
	if err := node.Decode(&raw); err != nil {
		return err
	}
	labels := make(UpstreamLabels, len(raw))
	for key, value := range raw {
		if value.Kind == yaml.AliasNode && value.Alias != nil {
			value = *value.Alias
		}
		if value.Kind != yaml.ScalarNode {
			return fmt.Errorf("label '%s' must have a scalar value", key)
		}
		labels[key] = value.Value
	}
	*u = labels
	return nil
}

func (u *Upstream) GetApiConnectorTypes() []specs.ApiConnectorType {
	return lo.Map(u.Connectors, func(item *ApiConnectorConfig, index int) specs.ApiConnectorType {
		return item.GetApiConnectorType()
	})
}

func (u *Upstream) GetHeadApiConnectorType() specs.ApiConnectorType {
	return specs.GetApiConnectorType(u.HeadConnector)
}

type sortConnectorFunc func([]*ApiConnectorConfig) specs.ApiConnectorType

var sortConnectorsFunc = map[UpstreamMode]sortConnectorFunc{
	DefaultMode:  simplestConnector,
	StrictMode:   mostCapableConnector,
	ProviderMode: mostCapableConnector,
}

func (u *Upstream) GetBestConnector(upstreamMode UpstreamMode) specs.ApiConnectorType {
	filteredConnectors := lo.Filter(u.Connectors, func(item *ApiConnectorConfig, index int) bool {
		return item.GetApiConnectorType() != specs.UnknownType && !specs.IsAdditionalApiConnectorType(item.GetApiConnectorType())
	})

	if len(filteredConnectors) > 0 {
		if sortFunc, ok := sortConnectorsFunc[upstreamMode]; ok {
			return sortFunc(filteredConnectors)
		}
	}
	return specs.UnknownType
}

type ChainDefaults struct {
	PollInterval       time.Duration             `yaml:"poll-interval,omitempty"`
	Options            *chains.Options           `yaml:"options,omitempty"`
	LabelBalancing     *LabelBalancingConfig     `yaml:"label-balancing,omitempty"`
	Dispatch           *DispatchOptions          `yaml:"dispatch,omitempty"`
	LocalSubscriptions *LocalSubscriptionsConfig `yaml:"local-subscriptions,omitempty"`
	ValidateLag        *bool                     `yaml:"validate-lag,omitempty"`
	BalancingStrategy  BalancingStrategy         `yaml:"balancing-strategy,omitempty"`
	HeadThrottle       *HeadThrottleConfig       `yaml:"head-throttle,omitempty"`
}

// ValidateLagFor resolves whether the chain supervisor should derive upstream
// status from cross-upstream head lag (marking laggards SYNCING). A per-chain
// chain-defaults override wins; otherwise it defaults to enabled only in strict
// mode.
func (u *UpstreamConfig) ValidateLagFor(chainName string) bool {
	if u == nil {
		return false
	}
	if u.ChainDefaults != nil {
		if defaults, ok := u.ChainDefaults[chainName]; ok && defaults != nil && defaults.ValidateLag != nil {
			return *defaults.ValidateLag
		}
	}
	return u.Mode.IsStrict()
}

// LocalSubscriptionsConfig controls per-chain local subscription synthesis
// (newHeads/logs/newPendingTransactions). Enable is the master switch; per-type
// fields override it. All default to true (enabled), preserving the behavior of
// always synthesizing locally when the chain has the capability. The synthetic
// drpc_pendingTransactions method has no node-backed equivalent and is never
// affected by these flags.
type LocalSubscriptionsConfig struct {
	Enable                       *bool `yaml:"enable"`           // master: enable/disable all local synthesis
	EnableNewHeads               *bool `yaml:"enable-new-heads"` // explicit override, wins over Enable
	EnableLogs                   *bool `yaml:"enable-logs"`
	EnableNewPendingTransactions *bool `yaml:"enable-new-pending-transactions"`
}

// LocalSubSettings is the resolved per-chain decision for which local
// subscription sources to synthesize.
type LocalSubSettings struct {
	NewHeads  bool
	Logs      bool
	PendingTx bool
}

// LocalSubSettings resolves the effective local-synthesis decision for a chain.
// Defaults are resolved at read time (no setDefaults needed), mirroring
// GetDispatchOptions. Per type: explicit per-type value wins, else the master
// Enable, else true (enabled).
func (u *UpstreamConfig) LocalSubSettings(chainName string) LocalSubSettings {
	settings := LocalSubSettings{NewHeads: true, Logs: true, PendingTx: true}
	if u == nil || u.ChainDefaults == nil {
		return settings
	}
	defaults := u.ChainDefaults[chainName]
	if defaults == nil || defaults.LocalSubscriptions == nil {
		return settings
	}
	ls := defaults.LocalSubscriptions
	base := lo.FromPtrOr(ls.Enable, true)
	settings.NewHeads = lo.FromPtrOr(ls.EnableNewHeads, base)
	settings.Logs = lo.FromPtrOr(ls.EnableLogs, base)
	settings.PendingTx = lo.FromPtrOr(ls.EnableNewPendingTransactions, base)
	return settings
}

// LabelBalancingConfig enables priority-group balancing: upstreams tagged with
// group-labels are served in the configured Order, falling through to the next
// group when the current one can't serve. Within a group the usual rating order
// applies. See docs/nodecore/05-upstream-config.md.
type LabelBalancingConfig struct {
	// Order is the ordered list of group label names, highest priority first.
	Order []string `yaml:"order"`
	// PassOnError, when true, jumps to the next group on a retryable error even
	// if the current group still has untried upstreams. When false (default), a
	// retryable error retries within the current group and only advances once
	// the current group has no selectable upstream left.
	PassOnError bool `yaml:"pass-on-error"`
	// IncludeDefault, when true (the default), routes upstreams that carry none
	// of the Order labels as a final fallback group tried after all configured
	// groups. When false those upstreams are excluded while label-balancing is
	// active.
	IncludeDefault *bool `yaml:"include-default"`
}

func (l *LabelBalancingConfig) validate() error {
	if len(l.Order) == 0 {
		return errors.New("label-balancing order must contain at least one label")
	}
	seen := mapset.NewThreadUnsafeSet[string]()
	for _, label := range l.Order {
		if label == "" {
			return errors.New("label-balancing order must not contain an empty label")
		}
		if seen.Contains(label) {
			return fmt.Errorf("label-balancing order contains a duplicate label '%s'", label)
		}
		seen.Add(label)
	}
	return nil
}

type DispatchOptions struct {
	Broadcast    *bool `yaml:"broadcast"`
	MaximumValue *bool `yaml:"maximum-value"`
	NotNull      *bool `yaml:"not-null"`
}

type FailsafeConfig struct {
	HedgeConfig   *HedgeConfig   `yaml:"hedge"`
	TimeoutConfig *TimeoutConfig `yaml:"timeout"`
	RetryConfig   *RetryConfig   `yaml:"retry"`
}

type ScorePolicyConfig struct {
	CalculationInterval         time.Duration `yaml:"calculation-interval"`
	CalculationFunctionName     string        `yaml:"calculation-function-name"`      // a func name from a 'defaultRatingFunctions' map
	CalculationFunctionFilePath string        `yaml:"calculation-function-file-path"` // a path to the file with a function

	calculationFunc goja.Callable
}

type IntegrityConfig struct {
	Enabled bool `yaml:"enabled"`
}

type ApiConnectorConfig struct {
	Type    string            `yaml:"type,omitempty"`
	Url     string            `yaml:"url,omitempty"`
	Headers map[string]string `yaml:"headers,omitempty"`
	Ca      string            `yaml:"ca,omitempty"`
	// ResponseHeaderDeny lists upstream response-header names that must
	// NOT be forwarded to the client, in addition to the connector's
	// hard-coded defaults (hop-by-hop per RFC 7230 plus Set-Cookie /
	// Server). Matching is case-insensitive (HTTP header rules).
	ResponseHeaderDeny []string `yaml:"response-header-deny,omitempty"`
	// Settings carries per-transport connector tuning; see ConnectorSettings.
	Settings *ConnectorSettings `yaml:"settings,omitempty"`
}

// DefaultResponseTimeout is the budget of one upstream request - the whole exchange of an
// HTTP connector, one unary call of a gRPC one - that a connector without a response-timeout
// gets when the config is defaulted, in every mode but provider. See
// ApiConnectorConfig.setDefaults.
const DefaultResponseTimeout = 60 * time.Second

// ConnectorSettings groups per-connector tuning by the transport it applies to, so that
// settings for different connector kinds can be added without widening
// ApiConnectorConfig itself. Only the group matching the connector's own transport may be
// set - validate rejects the others rather than ignoring them silently.
type ConnectorSettings struct {
	Http *HttpConnectorSettings `yaml:"http,omitempty"`
	Grpc *GrpcConnectorSettings `yaml:"grpc,omitempty"`
}
type HttpConnectorSettings struct {
	ResponseTimeout *time.Duration `yaml:"response-timeout"`
}

// DefaultGrpcMaxResponseBytes lifts grpc-go's 4MB default receive cap: a proxy must not
// impose a lower response-size ceiling than its clients accept. Sui end-of-epoch
// checkpoints are well above 4MB, and Sui's own client accepts up to 512MB.
const DefaultGrpcMaxResponseBytes = 512 << 20

// maxGrpcMaxResponseBytes keeps the cap within what nodecore can pass on: its own gRPC
// servers (the dshackle NativeCall server and the chain ingress) keep grpc-go's default
// send cap of math.MaxInt32, so a larger message would be received only to fail on the
// way out.
const maxGrpcMaxResponseBytes = math.MaxInt32

type GrpcConnectorSettings struct {
	// MaxResponseSize caps one response message the connector receives - a unary reply
	// or one frame of a server stream. A size string such as "64MB" or "512KB".
	MaxResponseSize string `yaml:"max-response-size,omitempty"`
	// ResponseTimeout caps one unary call; 0 removes the cap. Server streams are outside
	// it: they live as long as the client's call.
	ResponseTimeout *time.Duration `yaml:"response-timeout,omitempty"`
}

var httpConnectorTypes = []specs.ApiConnectorType{
	specs.JsonRpcConnector,
	specs.TendermintConnector,
	specs.RestConnector,
	specs.RestIndexer,
	specs.RestAdditional,
}

func isHttpConnectorType(connectorType specs.ApiConnectorType) bool {
	return slices.Contains(httpConnectorTypes, connectorType)
}

// ResponseTimeout is the connector's own budget for one upstream request, 0 meaning none. It
// is the same question for every transport and reads the response-timeout of whichever
// settings group carries one: validation rejects a group that does not match the connector's
// transport, and setDefaults fills the matching one, so an HTTP or gRPC connector of a loaded
// config always has exactly one. The fallback to the default is for a config built by hand,
// which never went through setDefaults, and for a websocket connector, which has no such
// setting and does not use the value.
func (a *ApiConnectorConfig) ResponseTimeout() time.Duration {
	if a == nil || a.Settings == nil {
		return DefaultResponseTimeout
	}
	if a.Settings.Http != nil && a.Settings.Http.ResponseTimeout != nil {
		return *a.Settings.Http.ResponseTimeout
	}
	if a.Settings.Grpc != nil && a.Settings.Grpc.ResponseTimeout != nil {
		return *a.Settings.Grpc.ResponseTimeout
	}
	return DefaultResponseTimeout
}

// GrpcMaxResponseBytes is the grpc connector's receive cap in bytes.
func (a *ApiConnectorConfig) GrpcMaxResponseBytes() int {
	if a == nil || a.Settings == nil || a.Settings.Grpc == nil || a.Settings.Grpc.MaxResponseSize == "" {
		return DefaultGrpcMaxResponseBytes
	}
	// the string is checked by validate at config load; a hand-built config with a
	// malformed size keeps the default rather than failing every call
	size, err := parseSize(a.Settings.Grpc.MaxResponseSize)
	if err != nil || size > maxGrpcMaxResponseBytes {
		return DefaultGrpcMaxResponseBytes
	}
	return int(size)
}

func (s *ConnectorSettings) validate(connectorName string, connectorType specs.ApiConnectorType) error {
	if s == nil {
		return nil
	}
	if s.Http != nil {
		if !isHttpConnectorType(connectorType) {
			return fmt.Errorf("http settings are not applicable to the '%s' connector", connectorName)
		}
		if err := s.Http.validate(); err != nil {
			return err
		}
	}
	if s.Grpc != nil {
		if !specs.IsGrpcApiConnectorType(connectorType) {
			return fmt.Errorf("grpc settings are not applicable to the '%s' connector", connectorName)
		}
		if err := s.Grpc.validate(); err != nil {
			return err
		}
	}
	return nil
}

func (g *GrpcConnectorSettings) validate() error {
	if g.ResponseTimeout != nil && *g.ResponseTimeout < 0 {
		return errors.New("grpc response timeout can't be less than 0")
	}
	if g.MaxResponseSize == "" {
		return nil
	}
	size, err := parseSize(g.MaxResponseSize)
	if err != nil {
		return fmt.Errorf("grpc max-response-size: %s", err.Error())
	}
	if size > maxGrpcMaxResponseBytes {
		return fmt.Errorf("grpc max-response-size can't exceed %dMB", maxGrpcMaxResponseBytes>>20)
	}
	return nil
}

func (h *HttpConnectorSettings) validate() error {
	if h.ResponseTimeout != nil && *h.ResponseTimeout < 0 {
		return errors.New("http response timeout can't be less than 0")
	}
	return nil
}

func (a *ApiConnectorConfig) GetApiConnectorType() specs.ApiConnectorType {
	return specs.GetApiConnectorType(a.Type)
}

var registry = new(require.Registry)

func (s *ScorePolicyConfig) GetScoreFunc() (goja.Callable, error) {
	if s.calculationFunc == nil {
		sortUpstreams, err := s.compileFunc()
		if err != nil {
			panic(err)
		}
		s.calculationFunc = sortUpstreams
	}
	return s.calculationFunc, nil
}

// sameSettings compares the configured settings only, not the compiled function. Both sides
// come out of setDefaults, which always sets the section.
func (s *ScorePolicyConfig) sameSettings(other *ScorePolicyConfig) bool {
	return s.CalculationInterval == other.CalculationInterval &&
		s.CalculationFunctionName == other.CalculationFunctionName &&
		s.CalculationFunctionFilePath == other.CalculationFunctionFilePath
}

func (s *ScorePolicyConfig) compileFunc() (goja.Callable, error) {
	var tsFunc string
	if s.CalculationFunctionName != "" {
		tsFunc = defaultRatingFunctions[s.CalculationFunctionName]
	} else {
		funcBytes, err := os.ReadFile(s.CalculationFunctionFilePath)
		if err != nil {
			return nil, err
		}
		tsFunc = string(funcBytes)
	}

	result := api.Transform(tsFunc, api.TransformOptions{
		Loader: api.LoaderTS,
	})
	if len(result.Errors) > 0 {
		errorsText := lo.Map(result.Errors, func(item api.Message, index int) string {
			return item.Text
		})
		return nil, errors.New(strings.Join(errorsText, "; "))
	}

	vm := goja.New()
	_, err := vm.RunString(string(result.Code))
	if err != nil {
		return nil, err
	}
	registry.Enable(vm)
	console.Enable(vm)

	valueFunc := vm.Get("sortUpstreams")
	if valueFunc == nil {
		return nil, errors.New(`no sortUpstreams() function in the specified script`)
	}
	sortUpstreams, ok := goja.AssertFunction(valueFunc)
	if !ok {
		return nil, errors.New("sortUpstreams is not a function")
	}
	return sortUpstreams, nil
}

type RetryConfig struct {
	Attempts int            `yaml:"attempts"`
	Delay    time.Duration  `yaml:"delay"`
	MaxDelay *time.Duration `yaml:"max-delay"`
	Jitter   *time.Duration `yaml:"jitter"`
}

type HedgeConfig struct { // works only on the execution flow level
	Delay time.Duration `yaml:"delay"`
	Count int           `yaml:"max"`
}

type TimeoutConfig struct {
	Timeout time.Duration `yaml:"duration"`
}

type MethodsConfig struct {
	BanDuration    time.Duration `yaml:"ban-duration,omitempty"`
	EnableMethods  []string      `yaml:"enable,omitempty"`
	DisableMethods []string      `yaml:"disable,omitempty"`
}

func (u *UpstreamConfig) validate(rateLimitBudgetNames mapset.Set[string], torProxyUrl string) error {
	if err := u.Mode.Validate(); err != nil {
		return err
	}
	if err := u.ScorePolicyConfig.validate(); err != nil {
		return fmt.Errorf("error during score policy config validation, cause: %s", err.Error())
	}

	if u.LabelBalancing != nil {
		if err := u.LabelBalancing.validate(); err != nil {
			return fmt.Errorf("error during label-balancing config validation, cause: %s", err.Error())
		}
	}

	if err := u.BalancingStrategy.validate(); err != nil {
		return err
	}

	if err := u.CompatibleClients.validate(); err != nil {
		return err
	}

	for chain, chainDefault := range u.ChainDefaults {
		if !chains.IsSupported(chain) {
			return fmt.Errorf("error during chain defaults validation, cause: not supported chain %s", chain)
		}
		if err := chainDefault.validate(); err != nil {
			return fmt.Errorf("error during chain '%s' defaults validation, cause: %s", chain, err.Error())
		}
	}

	if err := u.FailsafeConfig.validate(); err != nil {
		return fmt.Errorf("error during failsafe validation of upstream-conifg: %s", err.Error())
	}

	if len(u.Upstreams) == 0 {
		return errors.New("there must be at least one upstream in the config")
	}

	idSet := mapset.NewThreadUnsafeSet[string]()
	for i, upstream := range u.Upstreams {
		if upstream.Id == "" {
			return fmt.Errorf("error during upstream validation, cause: no upstream id under index %d", i)
		}
		if idSet.Contains(upstream.Id) {
			return fmt.Errorf("error during upstream validation, cause: upstream with id '%s' already exists", upstream.Id)
		}
		if err := upstream.validate(torProxyUrl); err != nil {
			return fmt.Errorf("error during upstream '%s' validation, cause: %s", upstream.Id, err.Error())
		}
		// Validate rate limit budget reference
		if upstream.RateLimitBudget != "" && !rateLimitBudgetNames.Contains(upstream.RateLimitBudget) {
			return fmt.Errorf("upstream '%s' references non-existent rate limit budget '%s'", upstream.Id, upstream.RateLimitBudget)
		}
		if upstream.RateLimitAutoTune != nil {
			if err := upstream.RateLimitAutoTune.validate(); err != nil {
				return fmt.Errorf("error during rate limit auto-tune config validation, cause: %s", err.Error())
			}
		}
		idSet.Add(upstream.Id)
	}

	return nil
}

func (s *ScorePolicyConfig) validate() error {
	if s.CalculationInterval <= 0 {
		return errors.New("the calculation interval can't be less than 0")
	}
	if s.CalculationFunctionName != "" && s.CalculationFunctionFilePath != "" {
		return errors.New("one setting must be specified - either 'calculation-function' or 'calculation-function-file-path'")
	}
	if s.CalculationFunctionName != "" {
		_, ok := defaultRatingFunctions[s.CalculationFunctionName]
		if !ok {
			return fmt.Errorf("'%s' default function doesn't exist", s.CalculationFunctionName)
		}
	}
	_, err := s.compileFunc()
	if err != nil {
		return fmt.Errorf("couldn't read a ts script, %s", err.Error())
	}
	return nil
}

func (f *FailsafeConfig) validate() error {
	if f.HedgeConfig != nil {
		if err := f.HedgeConfig.validate(); err != nil {
			return fmt.Errorf("hedge config validation error - %s", err.Error())
		}
	}
	if f.RetryConfig != nil {
		if err := f.RetryConfig.validate(); err != nil {
			return fmt.Errorf("retry config validation error - %s", err.Error())
		}
	}
	return nil
}

func (r *RetryConfig) validate() error {
	if r.Attempts < 1 {
		return errors.New("the number of attempts can't be less than 1")
	}
	if r.Delay < 0 {
		return errors.New("the retry delay can't be less than 0")
	}
	if r.MaxDelay != nil && *r.MaxDelay <= 0 {
		return errors.New("the retry max delay can't be less than 0")
	}
	if r.Jitter != nil && *r.Jitter <= 0 {
		return errors.New("the retry jitter can't be 0")
	}
	if r.MaxDelay != nil && r.Delay > *r.MaxDelay {
		return errors.New("the retry delay can't be greater than the retry max delay")
	}
	return nil
}

func (h *HedgeConfig) validate() error {
	if h.Count <= 0 {
		return errors.New("the number of hedges can't be less than 1")
	}
	if h.Delay.Milliseconds() < 50 {
		return errors.New("the hedge delay can't be less than 50ms")
	}
	return nil
}

func (u *Upstream) validate(torProxyUrl string) error {
	if !chains.IsSupported(u.ChainName) {
		return fmt.Errorf("not supported chain '%s'", u.ChainName)
	}

	if len(u.Connectors) == 0 {
		return fmt.Errorf("there must be at least one upstream connector")
	}

	if u.RateLimit != nil {
		if err := u.RateLimit.validate(); err != nil {
			return fmt.Errorf("error during rate limit validation, cause: %s", err.Error())
		}
	}

	onlyAdditional := len(u.Connectors) == 1 && specs.IsAdditionalApiConnectorType(u.Connectors[0].GetApiConnectorType())
	if onlyAdditional {
		return fmt.Errorf(
			"additional api connector %s can't be the only upstream connector, there must be at least one plain connector %s",
			u.Connectors[0].GetApiConnectorType(),
			specs.GetPlainApiConnectorType(),
		)
	}

	specName := chains.GetMethodSpecNameByChainName(u.ChainName)
	specConnectors := specs.GetSpecConnectors(specName)
	connectorTypeSet := mapset.NewThreadUnsafeSet[specs.ApiConnectorType]()
	for _, connector := range u.Connectors {
		if connectorTypeSet.Contains(connector.GetApiConnectorType()) {
			return fmt.Errorf("there can be only one connector of type '%s'", connector.Type)
		}
		if err := connector.validate(torProxyUrl); err != nil {
			return err
		}
		// A connector the chain's spec doesn't declare serves no method at all: it would
		// be dialed for nothing and misrepresent the upstream's transports.
		if !slices.Contains(specConnectors, connector.GetApiConnectorType()) {
			return fmt.Errorf("connector '%s' is not supported by the '%s' method spec of chain '%s'", connector.Type, specName, u.ChainName)
		}
		connectorTypeSet.Add(connector.GetApiConnectorType())
	}

	if err := u.validateHeadConnector(); err != nil {
		return err
	}
	if err := u.validateHeadMode(); err != nil {
		return err
	}

	if !connectorTypeSet.Contains(u.GetHeadApiConnectorType()) {
		return fmt.Errorf("there is no '%s' connector for head", u.HeadConnector)
	}

	if err := u.FailsafeConfig.validate(); err != nil {
		return err
	}

	if err := u.Methods.validate(); err != nil {
		return err
	}

	if err := u.Options.Validate(); err != nil {
		return err
	}

	for _, label := range u.GroupLabels {
		if label == "" {
			return errors.New("group-labels must not contain an empty label")
		}
	}

	if err := u.validateLabels(); err != nil {
		return err
	}

	if err := u.validateLowerBounds(); err != nil {
		return err
	}

	return nil
}

// validateLabels iterates the labels in sorted key order so that a config with several
// invalid labels always reports the same one - map iteration order is random.
func (u *Upstream) validateLabels() error {
	for _, label := range slices.Sorted(maps.Keys(u.Labels)) {
		if label == "" {
			return errors.New("labels must not contain an empty key")
		}
		if u.Labels[label] == "" {
			return fmt.Errorf("label '%s' must have a non-empty value", label)
		}
	}
	return nil
}

// validateLowerBounds iterates in sorted key order so the reported error is deterministic.
func (u *Upstream) validateLowerBounds() error {
	for _, key := range slices.Sorted(maps.Keys(u.LowerBounds)) {
		if !slices.Contains(LowerBoundTypeNames, key) {
			return fmt.Errorf("lower-bounds: unknown bound type '%s', allowed: %s", key, strings.Join(LowerBoundTypeNames, ", "))
		}
		setting := u.LowerBounds[key]
		switch setting.Type {
		case FixedLowerBound:
			if setting.Value < 1 {
				return fmt.Errorf("lower-bounds: bound '%s' must be >= 1, got %d", key, setting.Value)
			}
		case HeadLowerBound:
			if setting.Value >= 0 {
				return fmt.Errorf("lower-bounds: head bound '%s' must be negative, got %d", key, setting.Value)
			}
		default:
			return fmt.Errorf("lower-bounds: bound '%s' has unknown type '%s', allowed: fixed, head", key, setting.Type)
		}
	}
	return nil
}

func (u *Upstream) validateHeadMode() error {
	switch u.HeadMode {
	case HeadModeSubscribe, HeadModePoll:
		return nil
	default:
		return fmt.Errorf("invalid head-mode '%s', expected 'subscribe' or 'poll'", u.HeadMode)
	}
}

func (u *Upstream) validateHeadConnector() error {
	if err := specs.ValidateApiConnectorType(u.HeadConnector); err != nil {
		return fmt.Errorf("invalid head connector, %s", err.Error())
	}
	if specs.IsAdditionalApiConnectorType(u.GetHeadApiConnectorType()) {
		return fmt.Errorf("additional api connector type '%s' is forbidden for head connector", u.GetHeadApiConnectorType())
	}
	return nil
}

func (m *MethodsConfig) validate() error {
	if m.BanDuration <= 0 {
		return errors.New("the method ban duration can't be less than 0")
	}

	enabled := mapset.NewThreadUnsafeSet[string]()

	for _, enabledMethod := range m.EnableMethods {
		enabled.Add(enabledMethod)
	}

	for _, disabledMethod := range m.DisableMethods {
		if enabled.Contains(disabledMethod) {
			return fmt.Errorf("the method '%s' must not be enabled and disabled at the same time", disabledMethod)
		}
	}

	return nil
}

func (c *ChainDefaults) validate() error {
	if c.Options != nil {
		if err := c.Options.Validate(); err != nil {
			return err
		}
	}
	if c.LabelBalancing != nil {
		if err := c.LabelBalancing.validate(); err != nil {
			return err
		}
	}
	if err := c.BalancingStrategy.validate(); err != nil {
		return err
	}
	if c.HeadThrottle != nil {
		if err := c.HeadThrottle.validate(); err != nil {
			return err
		}
	}
	return nil
}

func (a *ApiConnectorConfig) validate(torProxyUrl string) error {
	if err := specs.ValidateApiConnectorType(a.Type); err != nil {
		return err
	}

	if err := a.Settings.validate(a.Type, a.GetApiConnectorType()); err != nil {
		return err
	}

	if a.Url == "" {
		return fmt.Errorf("url must be specified for connector '%s'", a.Type)
	}
	parsedUrl, err := url.Parse(a.Url)
	if err != nil {
		return fmt.Errorf("invalid url for connector '%s' - %s", a.Type, err.Error())
	}
	if parsedUrl.Scheme == "" || parsedUrl.Host == "" {
		return fmt.Errorf("invalid url for connector '%s' - scheme and host are required", a.Type)
	}
	if strings.HasSuffix(parsedUrl.Hostname(), ".onion") {
		if specs.IsGrpcApiConnectorType(a.GetApiConnectorType()) {
			// the grpc connectors dial directly (no SOCKS5 support); reject at
			// config time instead of failing at dial time with no hint
			return fmt.Errorf("onion endpoints are not supported for the '%s' connector", a.Type)
		}
		if torProxyUrl == "" {
			return errors.New("tor proxy url is required for onion endpoints")
		}
	}

	return nil
}

func simplestConnector(configs []*ApiConnectorConfig) specs.ApiConnectorType {
	return lo.MinBy(configs, func(a *ApiConnectorConfig, b *ApiConnectorConfig) bool {
		return a.GetApiConnectorType() < b.GetApiConnectorType()
	}).GetApiConnectorType()
}

func mostCapableConnector(configs []*ApiConnectorConfig) specs.ApiConnectorType {
	return lo.MaxBy(configs, func(a *ApiConnectorConfig, b *ApiConnectorConfig) bool {
		return a.GetApiConnectorType() > b.GetApiConnectorType()
	}).GetApiConnectorType()
}
