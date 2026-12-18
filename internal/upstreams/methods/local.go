package methods

import (
	specs "github.com/drpcorg/public/pkg/methods"
)

// Kinds flow.LocalRequestProcessor implements; keep in sync with its switch.
var servedLocalHandlers = map[specs.LocalHandler]bool{
	specs.LocalHandlerChainId:    true,
	specs.LocalHandlerNetVersion: true,
	specs.LocalHandlerWeb3Sha3:   true,
}

// LocalHandler falls back to the built-in handlers of eth_chainId and net_version.
func LocalHandler(method *specs.Method) specs.LocalHandler {
	if method == nil || !method.IsLocal() {
		return ""
	}
	if handler := method.LocalHandler(); handler != "" {
		return handler
	}
	switch method.Name {
	case specs.EthChainId:
		return specs.LocalHandlerChainId
	case specs.NetVersion:
		return specs.LocalHandlerNetVersion
	}
	return ""
}

// ServedLocally is false for a local method whose handler nodecore lacks: it is forwarded.
func ServedLocally(method *specs.Method) bool {
	if method == nil || !method.IsLocal() {
		return false
	}
	if _, ok := method.LocalResult(); ok {
		return true
	}
	handler := LocalHandler(method)
	return handler == "" || servedLocalHandlers[handler]
}
