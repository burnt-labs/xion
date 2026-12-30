package indexer

import (
	"context"

	"cosmossdk.io/log/v2"

	indexerauthz "github.com/burnt-labs/xion/indexer/authz"
	indexerfeegrant "github.com/burnt-labs/xion/indexer/feegrant"
)

// newUnavailable returns a StreamService without a database. Every query
// answers with reason.
func newUnavailable(reason string, log log.Logger) *StreamService {
	ss := &StreamService{log: log}
	ss.refuse(reason)
	return ss
}

// gatedAuthz and gatedFeegrant refuse queries while the service is unavailable.
type gatedAuthz struct{ ss *StreamService }

type gatedFeegrant struct{ ss *StreamService }

func (g gatedAuthz) Grants(ctx context.Context, req *indexerauthz.QueryGrantsRequest) (*indexerauthz.QueryGrantsResponse, error) {
	if err := g.ss.refusal(); err != nil {
		return nil, err
	}
	return g.ss.authzQuerier.Grants(ctx, req)
}

func (g gatedAuthz) GranterGrants(ctx context.Context, req *indexerauthz.QueryGranterGrantsRequest) (*indexerauthz.QueryGranterGrantsResponse, error) {
	if err := g.ss.refusal(); err != nil {
		return nil, err
	}
	return g.ss.authzQuerier.GranterGrants(ctx, req)
}

func (g gatedAuthz) GranteeGrants(ctx context.Context, req *indexerauthz.QueryGranteeGrantsRequest) (*indexerauthz.QueryGranteeGrantsResponse, error) {
	if err := g.ss.refusal(); err != nil {
		return nil, err
	}
	return g.ss.authzQuerier.GranteeGrants(ctx, req)
}

func (g gatedFeegrant) Allowance(ctx context.Context, req *indexerfeegrant.QueryAllowanceRequest) (*indexerfeegrant.QueryAllowanceResponse, error) {
	if err := g.ss.refusal(); err != nil {
		return nil, err
	}
	return g.ss.feegrantQuerier.Allowance(ctx, req)
}

func (g gatedFeegrant) Allowances(ctx context.Context, req *indexerfeegrant.QueryAllowancesRequest) (*indexerfeegrant.QueryAllowancesResponse, error) {
	if err := g.ss.refusal(); err != nil {
		return nil, err
	}
	return g.ss.feegrantQuerier.Allowances(ctx, req)
}

func (g gatedFeegrant) AllowancesByGranter(ctx context.Context, req *indexerfeegrant.QueryAllowancesByGranterRequest) (*indexerfeegrant.QueryAllowancesByGranterResponse, error) {
	if err := g.ss.refusal(); err != nil {
		return nil, err
	}
	return g.ss.feegrantQuerier.AllowancesByGranter(ctx, req)
}
