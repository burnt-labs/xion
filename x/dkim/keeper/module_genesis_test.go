package keeper_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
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
	// then revoked.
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
		Signer:  src.govModAddr,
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

// revokedSet lists every entry in the revocation registry.
func revokedSet(t *testing.T, f *TestFixture) []string {
	t.Helper()
	iter, err := f.k.RevokedKeys.Iterate(f.ctx, nil)
	require.NoError(t, err)
	keys, err := iter.Keys()
	require.NoError(t, err)
	return keys
}

// After a revoke and after an unrevoke, an export/import round trip through
// AppModule keeps exactly the revoked set the source chain held.
func TestAppModuleGenesisRoundTripAfterRevokeAndUnrevoke(t *testing.T) {
	cdc := moduletestutil.MakeTestEncodingConfig().Codec
	pemA, pubA := genRSAKeyPair(t)
	pemB, pubB := genRSAKeyPair(t)
	hashA, hashB := canonicalRevokedEntry(t, pubA), canonicalRevokedEntry(t, pubB)

	src := SetupTest(t)
	for _, pemKey := range [][]byte{pemA, pemB} {
		_, err := src.msgServer.RevokeDkimPubKey(src.ctx, &types.MsgRevokeDkimPubKey{
			Signer:  src.govModAddr,
			Domain:  "revoked.example",
			PrivKey: pemKey,
		})
		require.NoError(t, err)
	}

	// Round trip after revoke: both keys stay revoked.
	exported := src.appModule.ExportGenesis(src.ctx, cdc)
	var afterRevoke types.GenesisState
	require.NoError(t, cdc.UnmarshalJSON(exported, &afterRevoke))
	require.ElementsMatch(t, []string{hashA, hashB}, afterRevoke.RevokedPubkeys)

	mid := SetupTest(t)
	require.NotPanics(t, func() { mid.appModule.InitGenesis(mid.ctx, cdc, exported) })
	require.ElementsMatch(t, []string{hashA, hashB}, revokedSet(t, mid))

	// Governance restores A on the imported chain.
	_, err := mid.msgServer.UnrevokeDkimPubKey(mid.ctx, &types.MsgUnrevokeDkimPubKey{
		Authority: mid.govModAddr,
		PubKey:    pubA,
	})
	require.NoError(t, err)

	// Round trip after unrevoke: only B stays revoked.
	exported = mid.appModule.ExportGenesis(mid.ctx, cdc)
	var afterUnrevoke types.GenesisState
	require.NoError(t, cdc.UnmarshalJSON(exported, &afterUnrevoke))
	require.Equal(t, []string{hashB}, afterUnrevoke.RevokedPubkeys)

	dst := SetupTest(t)
	require.NotPanics(t, func() { dst.appModule.InitGenesis(dst.ctx, cdc, exported) })
	require.Equal(t, []string{hashB}, revokedSet(t, dst))
	require.JSONEq(t, string(exported), string(dst.appModule.ExportGenesis(dst.ctx, cdc)))

	_, err = dst.msgServer.AddDkimPubKeys(dst.ctx, &types.MsgAddDkimPubKeys{
		Authority:   dst.govModAddr,
		DkimPubkeys: []types.DkimPubKey{{Domain: "restored.example", Selector: "s1", PubKey: pubA}},
	})
	require.NoError(t, err, "restored key can be registered after import")
	_, err = dst.msgServer.AddDkimPubKeys(dst.ctx, &types.MsgAddDkimPubKeys{
		Authority:   dst.govModAddr,
		DkimPubkeys: []types.DkimPubKey{{Domain: "revoked.example", Selector: "s1", PubKey: pubB}},
	})
	require.ErrorIs(t, err, types.ErrInvalidatedKey)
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
	has, err := f.k.RevokedKeys.Has(f.ctx, canonicalRevokedEntry(t, revokedPubKey))
	require.NoError(t, err)
	require.True(t, has)
}

// canonicalRevokedEntry computes base64(SHA-256(PKCS#1(key))) for a base64 DER
// RSA key, independently of the module's helpers.
func canonicalRevokedEntry(t *testing.T, derB64 string) string {
	t.Helper()
	der, err := base64.StdEncoding.DecodeString(derB64)
	require.NoError(t, err)
	pub, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		pub, err = x509.ParsePKCS1PublicKey(der)
	}
	require.NoError(t, err)
	rsaPub, ok := pub.(*rsa.PublicKey)
	require.True(t, ok)
	sum := sha256.Sum256(x509.MarshalPKCS1PublicKey(rsaPub))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// A genesis may list a revoked key in the legacy form, the full DER key, which
// the genesis validator accepts. It must block the key exactly as a hash entry
// does, whichever encoding governance later submits.
func TestAppModuleInitGenesisLegacyRevokedEntries(t *testing.T) {
	cdc := moduletestutil.MakeTestEncodingConfig().Codec
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	pkcs1 := base64.StdEncoding.EncodeToString(x509.MarshalPKCS1PublicKey(&key.PublicKey))
	pkixDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	pkix := base64.StdEncoding.EncodeToString(pkixDER)
	want := canonicalRevokedEntry(t, pkcs1)

	for name, entry := range map[string]string{"pkcs1 entry": pkcs1, "pkix entry": pkix} {
		t.Run(name, func(t *testing.T) {
			gs := types.GenesisState{Params: types.DefaultParams(), RevokedPubkeys: []string{entry}}
			require.NoError(t, gs.Validate())
			raw := cdc.MustMarshalJSON(&gs)

			f := SetupTest(t)
			require.NotPanics(t, func() { f.appModule.InitGenesis(f.ctx, cdc, raw) })

			has, err := f.k.RevokedKeys.Has(f.ctx, want)
			require.NoError(t, err)
			require.True(t, has, "the entry is stored as the hash the message path looks up")

			for _, enc := range []string{pkcs1, pkix} {
				_, err := f.msgServer.AddDkimPubKeys(f.ctx, &types.MsgAddDkimPubKeys{
					Authority:   f.govModAddr,
					DkimPubkeys: []types.DkimPubKey{{Domain: "revoked.example", Selector: "s1", PubKey: enc}},
				})
				require.ErrorIs(t, err, types.ErrInvalidatedKey)
			}

			// The export holds the hash, and a chain started from it keeps the block.
			exported := f.appModule.ExportGenesis(f.ctx, cdc)
			var exportedState types.GenesisState
			require.NoError(t, cdc.UnmarshalJSON(exported, &exportedState))
			require.Equal(t, []string{want}, exportedState.RevokedPubkeys)

			g := SetupTest(t)
			g.appModule.InitGenesis(g.ctx, cdc, exported)
			require.JSONEq(t, string(exported), string(g.appModule.ExportGenesis(g.ctx, cdc)))
			_, err = g.msgServer.AddDkimPubKeys(g.ctx, &types.MsgAddDkimPubKeys{
				Authority:   g.govModAddr,
				DkimPubkeys: []types.DkimPubKey{{Domain: "revoked.example", Selector: "s1", PubKey: pkix}},
			})
			require.ErrorIs(t, err, types.ErrInvalidatedKey)
		})
	}
}
