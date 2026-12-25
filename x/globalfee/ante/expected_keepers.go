package ante

import (
	"context"
	"time"

	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/x/auth/types"
	"github.com/cosmos/cosmos-sdk/x/authz"
	"github.com/cosmos/cosmos-sdk/x/feegrant"

	jwktypes "github.com/burnt-labs/xion/x/jwk/types"
)

// AccountKeeper defines the contract needed for AccountKeeper related APIs.
// Interface provides support to use non-sdk AccountKeeper for AnteHandler's decorators.
type AccountKeeper interface {
	GetParams(ctx sdk.Context) (params types.Params)
	GetAccount(ctx sdk.Context, addr sdk.AccAddress) sdk.AccountI
	SetAccount(ctx sdk.Context, acc sdk.AccountI)
	GetModuleAddress(moduleName string) sdk.AccAddress
}

// FeegrantKeeper defines the expected feegrant keeper.
type FeegrantKeeper interface {
	UseGrantedFees(ctx sdk.Context, granter, grantee sdk.AccAddress, fee sdk.Coins, msgs []sdk.Msg) error
}

// The interfaces below are the read-only lookups the zero-fee bypass
// pre-check uses. They are kept narrow so the ante package never needs the
// app or a concrete keeper type.

// BypassBankKeeper reads what a xion send needs from x/bank.
type BypassBankKeeper interface {
	SpendableCoin(ctx context.Context, addr sdk.AccAddress, denom string) sdk.Coin
	IsSendEnabledCoins(ctx context.Context, coins ...sdk.Coin) error
	BlockedAddr(addr sdk.AccAddress) bool
}

// BypassAuthzKeeper looks up the grant an authz MsgRevoke would delete.
type BypassAuthzKeeper interface {
	GetAuthorization(ctx context.Context, grantee, granter sdk.AccAddress, msgType string) (authz.Authorization, *time.Time)
}

// BypassFeegrantKeeper looks up the allowance a MsgRevokeAllowance would delete.
type BypassFeegrantKeeper interface {
	GetAllowance(ctx context.Context, granter, grantee sdk.AccAddress) (feegrant.FeeAllowanceI, error)
}

// BypassXionKeeper reads the platform minimums a xion send must meet and the
// platform fee, in basis points, taken from what it pays out.
type BypassXionKeeper interface {
	GetPlatformMinimums(ctx sdk.Context) (sdk.Coins, error)
	GetPlatformPercentage(ctx sdk.Context) math.Int
}

// BypassJwkKeeper looks up the audience or claim a jwk delete would remove.
type BypassJwkKeeper interface {
	GetAudience(ctx sdk.Context, aud string) (jwktypes.Audience, bool)
	GetAudienceClaim(ctx sdk.Context, hash []byte) (jwktypes.AudienceClaim, bool)
}
