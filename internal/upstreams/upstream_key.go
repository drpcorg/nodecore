package upstreams

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"slices"

	"github.com/drpcorg/nodecore/internal/config"
	"github.com/drpcorg/nodecore/pkg/chains"
)

// upstreamKeyScheme is hashed first. A different way of computing the key
// gets another value here, which changes every key once.
const upstreamKeyScheme = "v1"

// upstreamKeyHashBytes is how much of the SHA-256 the key keeps: 12 hex
// characters. The hash only tells apart two versions of the settings under
// one id, so 48 bits are far more than enough.
const upstreamKeyHashBytes = 6

// upstreamKey names an upstream for a client: its id, a '-', and a hash of
// what says where its traffic goes - the chain and the type and URL of every
// connector. It depends on the config alone, so it is the same after a
// restart and on another nodecore with the same config, and it changes only
// when the id points somewhere else.
//
// The hashed parts are listed here by hand and taken as configured. A dump of
// the config struct, or a default that may change, would change keys between
// versions. The chain is hashed by its name: the number of the Chain constant
// moves when chains are added.
func upstreamKey(conf *config.Upstream, chain chains.Chain) string {
	endpoints := make([]*config.ApiConnectorConfig, 0, len(conf.Connectors))
	endpoints = append(endpoints, conf.Connectors...)
	// the order of the connectors in the config says nothing about the upstream
	slices.SortFunc(endpoints, func(a, b *config.ApiConnectorConfig) int {
		return cmp.Or(cmp.Compare(a.Type, b.Type), cmp.Compare(a.Url, b.Url))
	})

	hash := sha256.New()
	// every part goes in with its length, so no two lists of parts read the same
	writePart := func(part string) {
		_, _ = fmt.Fprintf(hash, "%d:%s", len(part), part)
	}
	writePart(upstreamKeyScheme)
	writePart(chain.String())
	for _, endpoint := range endpoints {
		writePart(endpoint.Type)
		writePart(endpoint.Url)
	}

	return fmt.Sprintf("%s-%x", conf.Id, hash.Sum(nil)[:upstreamKeyHashBytes])
}
