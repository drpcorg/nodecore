package upstreams

import (
	mapset "github.com/deckarep/golang-set/v2"
	"github.com/drpcorg/nodecore/internal/config"
	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams/methods"
	specs "github.com/drpcorg/public/pkg/methods"
	"github.com/rs/zerolog/log"
	"github.com/samber/lo"
)

// methodsRule builds the upstream's method set from the chain spec, the upstream's config,
// what a ban took away and what method detection found missing.
type methodsRule struct {
	upstreamId     string
	specName       string
	config         *config.MethodsConfig
	connectorTypes []specs.ApiConnectorType

	// banned is what a ban took away and unsupported is what method detection last reported.
	// They stay separate sets: an unban - which fires on a timer - must restore only what a
	// ban took away, never a method the node structurally lacks.
	banned      mapset.Set[string]
	permanent   mapset.Set[string]
	unsupported mapset.Set[string]

	// generation counts the resets. An unban is a timer that nothing can cancel, so it
	// carries the generation its ban was made in, and one from before a reset is ignored.
	generation uint64
}

// newMethodsRule tolerates a nil config: it is then an empty one.
func newMethodsRule(
	upstreamId, specName string,
	methodsConfig *config.MethodsConfig,
	connectorTypes []specs.ApiConnectorType,
) *methodsRule {
	if methodsConfig == nil {
		methodsConfig = &config.MethodsConfig{}
	}
	return &methodsRule{
		upstreamId:     upstreamId,
		specName:       specName,
		config:         methodsConfig,
		connectorTypes: connectorTypes,
		banned:         mapset.NewThreadUnsafeSet[string](),
		permanent:      mapset.NewThreadUnsafeSet[string](),
		unsupported:    mapset.NewThreadUnsafeSet[string](),
	}
}

// Reset forgets every ban and what method detection found missing. An unban that a ban
// armed earlier still arrives; the new generation makes it lift nothing, not even a ban of
// the same method made after the reset.
func (m *methodsRule) Reset() {
	m.banned = mapset.NewThreadUnsafeSet[string]()
	m.permanent = mapset.NewThreadUnsafeSet[string]()
	m.unsupported = mapset.NewThreadUnsafeSet[string]()
	m.generation++
}

// ban takes a method away for BanDuration: it asks to get the unban back after that long.
func (m *methodsRule) ban(state protocol.UpstreamState, event *protocol.BanMethodUpstreamStateEvent) stateChange {
	// A ban the config enables away is not worth recording: it would leave the method
	// enabled, fire a pointless unban later, and re-arm on the next failure. This sits on a
	// per-request path - MethodBanHook fires for every failing response - so it must stay
	// cheap and silent.
	if m.permanent.ContainsOne(event.Method) || m.forceEnabled(event.Method) {
		return stateUnchanged(state)
	}
	if event.Permanent {
		m.permanent.Add(event.Method)
	} else if m.banned.ContainsOne(event.Method) {
		return stateUnchanged(state)
	}
	log.Warn().Msgf("the method %s has been banned on upstream %s, permanently: %t", event.Method, m.upstreamId, event.Permanent)
	m.banned.Add(event.Method)
	state.UpstreamMethods = m.build()

	change := stateChanged(state)
	if !event.Permanent {
		change.later = []delayedEvent{{
			after: m.config.BanDuration,
			event: &protocol.UnbanMethodUpstreamStateEvent{Method: event.Method, Generation: m.generation},
		}}
	}
	return change
}

func (m *methodsRule) unban(state protocol.UpstreamState, event *protocol.UnbanMethodUpstreamStateEvent) stateChange {
	if event.Generation != m.generation || !m.banned.ContainsOne(event.Method) || m.permanent.ContainsOne(event.Method) {
		return stateUnchanged(state)
	}
	log.Warn().Msgf("the method %s has been unbanned on upstream %s", event.Method, m.upstreamId)
	m.banned.Remove(event.Method)
	state.UpstreamMethods = m.build()
	return stateChanged(state)
}

// detected replaces what method detection found missing: the event carries the whole set.
func (m *methodsRule) detected(state protocol.UpstreamState, event *protocol.UnsupportedMethodsUpstreamStateEvent) stateChange {
	if m.unsupported.Equal(event.Methods) {
		return stateUnchanged(state)
	}
	m.unsupported = event.Methods.Clone()
	for _, method := range m.unsupported.ToSlice() {
		if m.forceEnabled(method) {
			log.Warn().Msgf(
				"method %s is not supported by upstream %s but stays enabled because the config force-enables it",
				method, m.upstreamId,
			)
		}
	}
	state.UpstreamMethods = m.build()
	return stateChanged(state)
}

// build rebuilds the upstream's method set from the chain spec. Composition order is
// spec - unsupported - config disable - banned + config enable: methods.NewUpstreamMethods
// removes everything disabled before adding anything enabled, so putting both runtime
// subtractions in DisableMethods leaves config enable as the last word - the same
// precedence the ban path grants it.
func (m *methodsRule) build() methods.Methods {
	newConfig := &config.MethodsConfig{
		EnableMethods:  m.config.EnableMethods,
		DisableMethods: lo.Union(m.banned.ToSlice(), m.unsupported.ToSlice(), m.config.DisableMethods),
	}
	newMethods, _ := methods.NewUpstreamMethods(m.specName, newConfig, m.connectorTypes)
	return newMethods
}

func (m *methodsRule) forceEnabled(method string) bool {
	return methods.IsForceEnabled(m.config, specs.GetSpecMethodWithFallback(m.specName, method))
}
