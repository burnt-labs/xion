package types

import (
	"context"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	wasmvmtypes "github.com/CosmWasm/wasmvm/v3/types"

	sdk "github.com/cosmos/cosmos-sdk/types"

	jwktypes "github.com/burnt-labs/xion/x/jwk/types"
)

// JwkKeeper is the part of the x/jwk keeper this module reads.
type JwkKeeper interface {
	GetAudience(ctx sdk.Context, aud string) (jwktypes.Audience, bool)
	// IssuerKeysArePostQuantum reports whether every key that verifies the
	// tokens of an audience bound to issuerID is ML-DSA-65.
	IssuerKeysArePostQuantum(ctx sdk.Context, issuerID string) bool
}

// WasmViewKeeper is the part of the x/wasm keeper this module reads: wasmd's
// ViewKeeper and its bounded raw range read, which that interface leaves out.
type WasmViewKeeper interface {
	wasmtypes.ViewKeeper
	// QueryRawRange returns up to limit entries of the contract's state in
	// [start, end) and the key after the last one, nil when there is none.
	QueryRawRange(ctx context.Context, contractAddress sdk.AccAddress, start, end []byte, limit uint16, reverse bool) (results []wasmvmtypes.RawRangeEntry, nextKey []byte)
}
