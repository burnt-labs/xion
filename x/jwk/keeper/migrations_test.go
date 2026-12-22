package keeper_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/runtime"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	"github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"

	"github.com/burnt-labs/xion/x/jwk/keeper"
	"github.com/burnt-labs/xion/x/jwk/types"
)

func TestMigrate3To4(t *testing.T) {
	tests := []struct {
		name   string
		legacy map[string]string
		want   types.Params
		err    string
	}{
		{
			name: "mainnet params",
			legacy: map[string]string{
				"jwk/TimeOffset":    `"30000000000"`,
				"jwk/DeploymentGas": `"10000"`,
			},
			want: types.NewParams(30_000_000_000, 10_000),
		},
		{
			name: "custom params",
			legacy: map[string]string{
				"jwk/TimeOffset":    `"45000000000"`,
				"jwk/DeploymentGas": `"20000"`,
			},
			want: types.NewParams(45_000_000_000, 20_000),
		},
		{
			name: "missing keys",
			want: types.DefaultParams(),
		},
		{
			name:   "missing time offset",
			legacy: map[string]string{"jwk/DeploymentGas": `"20000"`},
			want:   types.NewParams(types.DefaultParams().TimeOffset, 20_000),
		},
		{
			name:   "missing deployment gas",
			legacy: map[string]string{"jwk/TimeOffset": `"45000000000"`},
			want:   types.NewParams(45_000_000_000, types.DefaultParams().DeploymentGas),
		},
		{
			name:   "malformed time offset",
			legacy: map[string]string{"jwk/TimeOffset": `"invalid"`},
			err:    "decode jwk/TimeOffset",
		},
		{
			name: "malformed deployment gas",
			legacy: map[string]string{
				"jwk/TimeOffset":    `"45000000000"`,
				"jwk/DeploymentGas": `invalid`,
			},
			err: "decode jwk/DeploymentGas",
		},
		{
			name:   "invalid deployment gas",
			legacy: map[string]string{"jwk/DeploymentGas": `"0"`},
			err:    "deployment gas must be positive",
		},
		{
			name:   "invalid time offset",
			legacy: map[string]string{"jwk/TimeOffset": `"0"`},
			err:    "time offset must be positive",
		},
		{
			name:   "time offset overflows int64",
			legacy: map[string]string{"jwk/TimeOffset": `"9223372036854775808"`},
			err:    "time offset exceeds max int64",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			storeKey := storetypes.NewKVStoreKey(types.StoreKey)
			legacyKey := storetypes.NewKVStoreKey("params")
			ctx := testutil.DefaultContextWithKeys(map[string]*storetypes.KVStoreKey{
				types.StoreKey: storeKey,
				"params":       legacyKey,
			}, nil, nil)
			cdc := codec.NewProtoCodec(codectypes.NewInterfaceRegistry())
			k := keeper.NewKeeper(cdc, storeKey, authtypes.NewModuleAddress(govtypes.ModuleName).String())
			before := types.NewParams(math.MaxInt64, 123)
			require.NoError(t, k.SetParams(ctx, before))
			for key, value := range tt.legacy {
				ctx.KVStore(legacyKey).Set([]byte(key), []byte(value))
			}

			m := keeper.NewMigrator(k, runtime.NewKVStoreService(legacyKey), codec.NewLegacyAmino())
			err := m.Migrate3To4(ctx)
			if tt.err != "" {
				require.ErrorContains(t, err, tt.err)
				require.Equal(t, before, k.GetParams(ctx))
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, k.GetParams(ctx))
		})
	}
}

func TestMigrate4To5(t *testing.T) {
	const key = `{"kty":"RSA","use":"sig","alg":"RS256","n":"x","e":"AQAB","kid":"k"}`
	authority := authtypes.NewModuleAddress(govtypes.ModuleName)
	user := authtypes.NewModuleAddress("ordinary-user")
	owner := authtypes.NewModuleAddress("audience-owner")
	hashOf := func(aud string) []byte {
		h := sha256.Sum256([]byte(aud))
		return h[:]
	}
	claimHashes := func(k keeper.Keeper, ctx sdk.Context) map[string]string {
		out := map[string]string{}
		for _, c := range k.GetAllAudienceClaims(ctx) {
			out[hex.EncodeToString(c.AudHash)] = c.Signer
		}
		return out
	}
	removedEvents := func(ctx sdk.Context) []string {
		var out []string
		for _, ev := range ctx.EventManager().Events() {
			if ev.Type != keeper.EventTypeUnbackedClaimRemoved {
				continue
			}
			attrs := map[string]string{}
			for _, a := range ev.Attributes {
				attrs[a.Key] = a.Value
			}
			out = append(out, attrs[keeper.AttributeKeyAudHash]+"/"+attrs[keeper.AttributeKeySigner])
		}
		return out
	}
	// v34 state: claims were open to any account.
	seed := func(t *testing.T, k keeper.Keeper, ctx sdk.Context) {
		t.Helper()
		k.SetAudienceClaim(ctx, hashOf("unused-claim"), user) // never used
		k.SetAudienceClaim(ctx, hashOf("live-aud"), owner)    // backs an audience
		k.SetAudience(ctx, types.Audience{Admin: owner.String(), Aud: "live-aud", Key: key})
		k.SetAudience(ctx, types.Audience{Admin: owner.String(), Aud: "claimless-aud", Key: key}) // predates claims
		k.SetAudienceClaim(ctx, hashOf("gov-pending"), authority)                                 // issued by governance, not yet used
		k.SetRetiredAudience(ctx, hashOf("old-name"), owner)
	}

	t.Run("removes only unused claims held by ordinary accounts", func(t *testing.T) {
		k, ctx := setupKeeperWithDefaultParams(t)
		seed(t, k, ctx)
		require.NoError(t, keeper.NewMigrator(k, nil, nil).Migrate4To5(ctx))

		require.Equal(t, map[string]string{
			hex.EncodeToString(hashOf("live-aud")):    owner.String(),
			hex.EncodeToString(hashOf("gov-pending")): authority.String(),
		}, claimHashes(k, ctx))
		require.Equal(t, []string{hex.EncodeToString(hashOf("unused-claim")) + "/" + user.String()}, removedEvents(ctx))
		require.Len(t, k.GetAllAudience(ctx), 2)
		require.True(t, k.IsRetiredAudience(ctx, hashOf("old-name")))

		srv := keeper.NewMsgServerImpl(k)
		// The former holder can no longer turn the claim into an audience.
		_, err := srv.CreateAudience(ctx, &types.MsgCreateAudience{Admin: user.String(), Aud: "unused-claim", Key: key})
		require.ErrorIs(t, err, sdkerrors.ErrNotFound)
		_, err = srv.CreateAudienceClaim(ctx, &types.MsgCreateAudienceClaim{Admin: user.String(), AudHash: hashOf("unused-claim")})
		require.ErrorIs(t, err, sdkerrors.ErrUnauthorized)
		// Governance's pending claim still works, and an owner still manages its audience.
		_, err = srv.CreateAudience(ctx, &types.MsgCreateAudience{Admin: authority.String(), Aud: "gov-pending", Key: key})
		require.NoError(t, err)
		_, err = srv.UpdateAudience(ctx, &types.MsgUpdateAudience{Admin: owner.String(), NewAdmin: owner.String(), Aud: "live-aud", Key: key})
		require.NoError(t, err)
	})

	t.Run("a second run changes nothing", func(t *testing.T) {
		k, ctx := setupKeeperWithDefaultParams(t)
		seed(t, k, ctx)
		m := keeper.NewMigrator(k, nil, nil)
		require.NoError(t, m.Migrate4To5(ctx))
		before := claimHashes(k, ctx)
		ctx = ctx.WithEventManager(sdk.NewEventManager())
		require.NoError(t, m.Migrate4To5(ctx))
		require.Equal(t, before, claimHashes(k, ctx))
		require.Empty(t, removedEvents(ctx))
	})

	t.Run("keeps every claim while public claims are allowed", func(t *testing.T) {
		k, ctx := setupKeeper(t)
		seed(t, k, ctx)
		before := claimHashes(k, ctx)
		require.NoError(t, keeper.NewMigrator(k, nil, nil).Migrate4To5(ctx))
		require.Equal(t, before, claimHashes(k, ctx))
		require.Empty(t, removedEvents(ctx))
	})
}

// rawPrefix returns every key/value under the given store prefix, in order.
func rawPrefix(t *testing.T, store storetypes.KVStore, pfx []byte) [][2][]byte {
	t.Helper()
	it := storetypes.KVStorePrefixIterator(store, pfx)
	defer it.Close()
	var out [][2][]byte
	for ; it.Valid(); it.Next() {
		out = append(out, [2][]byte{bytes.Clone(it.Key()), bytes.Clone(it.Value())})
	}
	return out
}

func TestMigrate5To6(t *testing.T) {
	storeKey := storetypes.NewKVStoreKey(types.StoreKey)
	legacyKey := storetypes.NewKVStoreKey("params")
	ctx := testutil.DefaultContextWithKeys(map[string]*storetypes.KVStoreKey{
		types.StoreKey: storeKey,
		"params":       legacyKey,
	}, nil, nil)
	cdc := codec.NewProtoCodec(codectypes.NewInterfaceRegistry())
	k := keeper.NewKeeper(cdc, storeKey, authtypes.NewModuleAddress(govtypes.ModuleName).String())

	// v5 state: params without the tracking fields, written as v5 wrote them.
	ctx.KVStore(storeKey).Set(types.ParamsKey, cdc.MustMarshal(&types.Params{TimeOffset: 7, DeploymentGas: 9}))
	admin := authtypes.NewModuleAddress("admin").String()
	k.SetAudience(ctx, types.Audience{Aud: "aud-1", Key: `{"kty":"RSA"}`, Admin: admin})
	k.SetAudience(ctx, types.Audience{Aud: "aud-2", Key: `{"kty":"EC"}`, Admin: admin})
	k.SetAudienceClaim(ctx, []byte("hash"), authtypes.NewModuleAddress("signer"))

	store := ctx.KVStore(storeKey)
	audBefore := rawPrefix(t, store, []byte(types.AudienceKeyPrefix))
	claimBefore := rawPrefix(t, store, []byte(types.AudienceClaimKeyPrefix))
	require.Len(t, audBefore, 2)
	require.Len(t, claimBefore, 1)

	m := keeper.NewMigrator(k, runtime.NewKVStoreService(legacyKey), codec.NewLegacyAmino())
	require.NoError(t, m.Migrate5To6(ctx))

	got := k.GetParams(ctx)
	require.Equal(t, uint64(7), got.TimeOffset)
	require.Equal(t, uint64(9), got.DeploymentGas)
	require.Equal(t, uint64(3600), got.JwksKeyGracePeriodSeconds)
	require.Equal(t, uint32(4), got.MaxKeysPerIssuer)
	require.Equal(t, uint64(100), got.ObservationRecordInterval)

	require.Equal(t, audBefore, rawPrefix(t, store, []byte(types.AudienceKeyPrefix)))
	require.Equal(t, claimBefore, rawPrefix(t, store, []byte(types.AudienceClaimKeyPrefix)))
	require.Empty(t, k.GetAllTrustedIssuers(ctx))
}

func TestMigrate5To6MissingParams(t *testing.T) {
	storeKey := storetypes.NewKVStoreKey(types.StoreKey)
	ctx := testutil.DefaultContextWithKeys(map[string]*storetypes.KVStoreKey{types.StoreKey: storeKey}, nil, nil)
	cdc := codec.NewProtoCodec(codectypes.NewInterfaceRegistry())
	k := keeper.NewKeeper(cdc, storeKey, authtypes.NewModuleAddress(govtypes.ModuleName).String())

	m := keeper.NewMigrator(k, nil, codec.NewLegacyAmino())
	require.NoError(t, m.Migrate5To6(ctx))
	require.Equal(t, types.DefaultParams(), k.GetParams(ctx))
}
