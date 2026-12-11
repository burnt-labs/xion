package keeper_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/collections"
	"cosmossdk.io/log/v2"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/x/dkim/keeper"
	v3 "github.com/burnt-labs/xion/x/dkim/migrations/v3"
	"github.com/burnt-labs/xion/x/dkim/types"
)

func TestNewMigrator(t *testing.T) {
	f := SetupTest(t)

	migrator := keeper.NewMigrator(f.k)
	require.NotNil(t, migrator)
}

func TestMigrate1to2(t *testing.T) {
	f := SetupTest(t)
	ctx := f.ctx.WithLogger(log.NewNopLogger())

	// Simulate v1 params without PublicInputIndices.
	oldParams := types.Params{
		VkeyIdentifier:     1,
		MaxPubkeySizeBytes: 2048,
	}
	err := f.k.Params.Set(ctx, oldParams)
	require.NoError(t, err)

	migrator := keeper.NewMigrator(f.k)
	err = migrator.Migrate1to2(ctx)
	require.NoError(t, err)

	newParams, err := f.k.Params.Get(ctx)
	require.NoError(t, err)
	require.Equal(t, oldParams.VkeyIdentifier, newParams.VkeyIdentifier)
	require.Equal(t, oldParams.MaxPubkeySizeBytes, newParams.MaxPubkeySizeBytes)
	require.Equal(t, types.DefaultPublicInputIndices(), newParams.PublicInputIndices)
}

// yahooS2048Default returns the default genesis record for yahoo.com/s2048.
func yahooS2048Default(t *testing.T) types.DkimPubKey {
	t.Helper()
	for _, record := range types.DefaultDkimPubKeys() {
		if record.Domain == v3.YahooDomain && record.Selector == v3.YahooS2048Selector {
			return record
		}
	}
	t.Fatal("yahoo.com/s2048 missing from the default DKIM records")
	return types.DkimPubKey{}
}

func TestMigrate2to3(t *testing.T) {
	key := collections.Join(v3.YahooDomain, v3.YahooS2048Selector)

	t.Run("adds yahoo.com/s2048 when missing", func(t *testing.T) {
		f := SetupTest(t)
		ctx := f.ctx.WithLogger(log.NewNopLogger())

		require.NoError(t, keeper.NewMigrator(f.k).Migrate2to3(ctx))

		got, err := f.k.DkimPubKeys.Get(ctx, key)
		require.NoError(t, err)
		want := yahooS2048Default(t)
		require.Equal(t, want.PubKey, got.PubKey)
		require.Equal(t, want.PoseidonHash, got.PoseidonHash)
		require.NotEmpty(t, got.PoseidonHash)

		hash, err := types.ComputePoseidonHash(got.PubKey)
		require.NoError(t, err)
		require.Equal(t, hash.Bytes(), got.PoseidonHash)

		// The key meets the message-path rules, including the minimum key size.
		params, err := f.k.Params.Get(ctx)
		require.NoError(t, err)
		require.NoError(t, types.ValidateDkimPubKeysWithRevocation(ctx, []types.DkimPubKey{got}, params, nil, true))
	})

	t.Run("leaves an existing yahoo.com/s2048 record alone", func(t *testing.T) {
		f := SetupTest(t)
		ctx := f.ctx.WithLogger(log.NewNopLogger())

		existing := yahooS2048Default(t)
		existing.PubKey = types.DefaultDkimPubKeys()[0].PubKey // any other valid key
		existing.PoseidonHash = []byte("existing")
		//nolint:govet // copylocks: protobuf message stored in collections.Map
		require.NoError(t, f.k.DkimPubKeys.Set(ctx, key, existing))

		require.NoError(t, keeper.NewMigrator(f.k).Migrate2to3(ctx))

		got, err := f.k.DkimPubKeys.Get(ctx, key)
		require.NoError(t, err)
		require.Equal(t, existing.PubKey, got.PubKey)
		require.Equal(t, []byte("existing"), got.PoseidonHash)
	})

	t.Run("skips the key when it has been revoked", func(t *testing.T) {
		f := SetupTest(t)
		ctx := f.ctx.WithLogger(log.NewNopLogger())

		params, err := f.k.Params.Get(ctx)
		require.NoError(t, err)
		pubKeyBytes, err := types.DecodePubKeyWithLimit(yahooS2048Default(t).PubKey, params.MaxPubkeySizeBytes)
		require.NoError(t, err)
		rsaKey, err := types.ParseRSAPublicKey(pubKeyBytes)
		require.NoError(t, err)
		canonical, err := types.CanonicalizeRSAPublicKey(rsaKey)
		require.NoError(t, err)
		require.NoError(t, f.k.RevokedKeys.Set(ctx, canonical, true))

		require.NoError(t, keeper.NewMigrator(f.k).Migrate2to3(ctx))

		has, err := f.k.DkimPubKeys.Has(ctx, key)
		require.NoError(t, err)
		require.False(t, has, "a revoked key must not be re-registered")
	})

	t.Run("replaces yahoo.com/s1024 with s2048 and keeps 2048-bit records", func(t *testing.T) {
		f := SetupTest(t)
		ctx := f.ctx.WithLogger(log.NewNopLogger()).WithEventManager(sdk.NewEventManager())

		// yahoo.com/s1024 as live networks hold it (1024-bit).
		s1024 := types.DkimPubKey{
			Domain:   "yahoo.com",
			Selector: "s1024",
			PubKey:   "MIGfMA0GCSqGSIb3DQEBAQUAA4GNADCBiQKBgQDrEee0Ri4Juz+QfiWYui/E9UGSXau/2P8LjnTD8V4Unn+2FAZVGE3kL23bzeoULYv4PeleB3gfmJiDJOKU3Ns5L4KJAUUHjFwDebt0NP+sBK0VKeTATL2Yr/S3bT/xhy+1xtj4RkdV7fVxTn56Lb4udUnwuxK4V5b5PdOKj/+XcwIDAQAB",
		}
		s1024Key := collections.Join(s1024.Domain, s1024.Selector)
		require.NoError(t, f.k.DkimPubKeys.Set(ctx, s1024Key, s1024))

		// A 2048-bit record under another selector on the same domain.
		other := types.DefaultDkimPubKeys()[0]
		other.Domain = "yahoo.com"
		other.Selector = "other"
		otherKey := collections.Join(other.Domain, other.Selector)
		//nolint:govet // copylocks: protobuf message stored in collections.Map
		require.NoError(t, f.k.DkimPubKeys.Set(ctx, otherKey, other))

		require.NoError(t, keeper.NewMigrator(f.k).Migrate2to3(ctx))

		has, err := f.k.DkimPubKeys.Has(ctx, s1024Key)
		require.NoError(t, err)
		require.False(t, has, "the 1024-bit key must be removed")
		got, err := f.k.DkimPubKeys.Get(ctx, otherKey)
		require.NoError(t, err)
		require.Equal(t, other.PubKey, got.PubKey)
		has, err = f.k.DkimPubKeys.Has(ctx, key)
		require.NoError(t, err)
		require.True(t, has)

		var removed int
		for _, ev := range ctx.EventManager().Events() {
			if ev.Type == v3.EventTypeWeakKeyRemoved {
				removed++
			}
		}
		require.Equal(t, 1, removed)
	})
}
