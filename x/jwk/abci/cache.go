package abci

import (
	"time"

	"github.com/burnt-labs/xion/x/jwk/fetcher"
	"github.com/burnt-labs/xion/x/jwk/types"
)

// JWKSCache is what the vote-extension handler needs from the node-local
// fetcher. Both methods are called on the consensus path and must not touch
// the network.
type JWKSCache interface {
	// SetTargets tells the cache which issuers to keep sets for.
	SetTargets(targets []fetcher.Target)
	// Observation returns the issuer's stable key set if it is fresh at now.
	Observation(issuerID string, now time.Time) (*types.CanonicalJWKS, bool)
}

// NoopCache observes nothing. A validator using it abstains for every issuer.
type NoopCache struct{}

var (
	_ JWKSCache = NoopCache{}
	_ JWKSCache = (*fetcher.Fetcher)(nil)
)

// SetTargets does nothing.
func (NoopCache) SetTargets([]fetcher.Target) {}

// Observation always reports no observation.
func (NoopCache) Observation(string, time.Time) (*types.CanonicalJWKS, bool) {
	return nil, false
}
