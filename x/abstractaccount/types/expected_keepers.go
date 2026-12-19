package types

import (
	sdk "github.com/cosmos/cosmos-sdk/types"

	jwktypes "github.com/burnt-labs/xion/x/jwk/types"
)

// JwkKeeper is the part of the x/jwk keeper this module reads.
type JwkKeeper interface {
	GetAudience(ctx sdk.Context, aud string) (jwktypes.Audience, bool)
}
