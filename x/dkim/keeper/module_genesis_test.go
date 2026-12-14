package keeper_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/collections"

	moduletestutil "github.com/cosmos/cosmos-sdk/types/module/testutil"

	"github.com/burnt-labs/xion/x/dkim/types"
)

// These tests drive genesis through AppModule.InitGenesis, the path the
// module manager takes on InitChain, rather than Keeper.InitGenesis.

func TestAppModuleGenesisRoundTripKeepsRevokedKeys(t *testing.T) {
	cdc := moduletestutil.MakeTestEncodingConfig().Codec
	pemKey, revokedPubKey := genRSAKeyPair(t)

	// Old chain: one active record and one record that governance added and
	// its owner then revoked.
	src := SetupTest(t)
	_, err := src.msgServer.AddDkimPubKeys(src.ctx, &types.MsgAddDkimPubKeys{
		Authority: src.govModAddr,
		DkimPubkeys: []types.DkimPubKey{
			exampleDkimRecord(),
			{Domain: "revoked.example", Selector: "s1", PubKey: revokedPubKey},
		},
	})
	require.NoError(t, err)
	_, err = src.msgServer.RevokeDkimPubKey(src.ctx, &types.MsgRevokeDkimPubKey{
		Signer:  src.addrs[0].String(),
		Domain:  "revoked.example",
		PrivKey: pemKey,
	})
	require.NoError(t, err)

	exported := src.appModule.ExportGenesis(src.ctx, cdc)
	var exportedState types.GenesisState
	require.NoError(t, cdc.UnmarshalJSON(exported, &exportedState))
	require.Len(t, exportedState.RevokedPubkeys, 1)
	revokedEntry := exportedState.RevokedPubkeys[0]

	// New chain started from the export.
	dst := SetupTest(t)
	require.NotPanics(t, func() { dst.appModule.InitGenesis(dst.ctx, cdc, exported) })

	has, err := dst.k.RevokedKeys.Has(dst.ctx, revokedEntry)
	require.NoError(t, err)
	require.True(t, has, "revoked key must survive export -> import")

	// The active record comes back exactly as exported.
	active, err := dst.k.DkimPubKeys.Get(dst.ctx, collections.Join("example.com", "s1"))
	require.NoError(t, err)
	srcActive, err := src.k.DkimPubKeys.Get(src.ctx, collections.Join("example.com", "s1"))
	require.NoError(t, err)
	require.Equal(t, srcActive, active)

	// A second export from the new chain matches the first one.
	require.JSONEq(t, string(exported), string(dst.appModule.ExportGenesis(dst.ctx, cdc)))

	// Governance cannot register the revoked key again on the new chain.
	_, err = dst.msgServer.AddDkimPubKeys(dst.ctx, &types.MsgAddDkimPubKeys{
		Authority:   dst.govModAddr,
		DkimPubkeys: []types.DkimPubKey{{Domain: "revoked.example", Selector: "s2", PubKey: revokedPubKey}},
	})
	require.ErrorIs(t, err, types.ErrInvalidatedKey)
	_, err = dst.k.DkimPubKeys.Get(dst.ctx, collections.Join("revoked.example", "s2"))
	require.ErrorIs(t, err, collections.ErrNotFound)
}

func TestAppModuleInitGenesisWithoutRevokedKeys(t *testing.T) {
	cdc := moduletestutil.MakeTestEncodingConfig().Codec
	record := exampleDkimRecord()
	// InitGenesis stores records as given; it does not recompute the hash.
	record.PoseidonHash = []byte("poseidon-hash-from-genesis")

	for name, revoked := range map[string][]string{"nil": nil, "empty": {}} {
		t.Run(name, func(t *testing.T) {
			f := SetupTest(t)
			genesis := cdc.MustMarshalJSON(&types.GenesisState{
				Params:         types.DefaultParams(),
				DkimPubkeys:    []types.DkimPubKey{record},
				RevokedPubkeys: revoked,
			})
			require.NotPanics(t, func() { f.appModule.InitGenesis(f.ctx, cdc, genesis) })

			stored, err := f.k.DkimPubKeys.Get(f.ctx, collections.Join(record.Domain, record.Selector))
			require.NoError(t, err)
			require.Equal(t, record, stored)

			iter, err := f.k.RevokedKeys.Iterate(f.ctx, nil)
			require.NoError(t, err)
			keys, err := iter.Keys()
			require.NoError(t, err)
			require.Empty(t, keys)

			// Nothing is revoked, so governance can still add a new key.
			_, pubKey := genRSAKeyPair(t)
			_, err = f.msgServer.AddDkimPubKeys(f.ctx, &types.MsgAddDkimPubKeys{
				Authority:   f.govModAddr,
				DkimPubkeys: []types.DkimPubKey{{Domain: "new.example", Selector: "s1", PubKey: pubKey}},
			})
			require.NoError(t, err)
		})
	}
}

func TestAppModuleInitGenesisRevokedStoreFaultPanics(t *testing.T) {
	cdc := moduletestutil.MakeTestEncodingConfig().Codec
	_, revokedPubKey := genRSAKeyPair(t)
	genesis := cdc.MustMarshalJSON(&types.GenesisState{
		Params:         types.DefaultParams(),
		DkimPubkeys:    []types.DkimPubKey{exampleDkimRecord()},
		RevokedPubkeys: []string{revokedPubKey},
	})

	f := SetupTest(t)
	f.faults.arm(types.DkimRevokedPrefix, true, false, false)
	require.PanicsWithError(t, errStoreFault.Error(), func() { f.appModule.InitGenesis(f.ctx, cdc, genesis) })

	f.faults.disarm()
	require.NotPanics(t, func() { f.appModule.InitGenesis(f.ctx, cdc, genesis) })
	has, err := f.k.RevokedKeys.Has(f.ctx, revokedPubKey)
	require.NoError(t, err)
	require.True(t, has)
}
