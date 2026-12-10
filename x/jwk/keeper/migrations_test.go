package keeper_test

import (
	"bytes"
	"math"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/runtime"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	"github.com/cosmos/cosmos-sdk/testutil"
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

func TestMigrate4to5(t *testing.T) {
	storeKey := storetypes.NewKVStoreKey(types.StoreKey)
	legacyKey := storetypes.NewKVStoreKey("params")
	ctx := testutil.DefaultContextWithKeys(map[string]*storetypes.KVStoreKey{
		types.StoreKey: storeKey,
		"params":       legacyKey,
	}, nil, nil)
	cdc := codec.NewProtoCodec(codectypes.NewInterfaceRegistry())
	k := keeper.NewKeeper(cdc, storeKey, authtypes.NewModuleAddress(govtypes.ModuleName).String())

	// v4 state: params without the tracking fields, written as v4 wrote them.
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
	require.NoError(t, m.Migrate4to5(ctx))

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

func TestMigrate4to5MissingParams(t *testing.T) {
	storeKey := storetypes.NewKVStoreKey(types.StoreKey)
	ctx := testutil.DefaultContextWithKeys(map[string]*storetypes.KVStoreKey{types.StoreKey: storeKey}, nil, nil)
	cdc := codec.NewProtoCodec(codectypes.NewInterfaceRegistry())
	k := keeper.NewKeeper(cdc, storeKey, authtypes.NewModuleAddress(govtypes.ModuleName).String())

	m := keeper.NewMigrator(k, nil, codec.NewLegacyAmino())
	require.NoError(t, m.Migrate4to5(ctx))
	require.Equal(t, types.DefaultParams(), k.GetParams(ctx))
}
