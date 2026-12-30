package keeper_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	"github.com/cosmos/cosmos-sdk/crypto/keys/mldsa65"
	"github.com/cosmos/cosmos-sdk/crypto/keys/multisig"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1eth"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	xionapp "github.com/burnt-labs/xion/app"
	"github.com/burnt-labs/xion/x/abstractaccount/keeper"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

func newMLDSA65Key(t *testing.T) (types.AccountKey, cryptotypes.PrivKey) {
	t.Helper()
	priv, err := mldsa65.GenPrivKey()
	require.NoError(t, err)
	return types.AccountKey{Scheme: types.KEY_SCHEME_ML_DSA_65, Key: priv.PubKey().Bytes()}, &priv
}

// TestSetAccountKeysAccountTypes calls the message server as if each account
// had signed, so only the account type decides.
func TestSetAccountKeysAccountTypes(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	k := app.AbstractAccountKeeper
	key, keyPriv := newMLDSA65Key(t)
	second, secondPriv := newMLDSA65Key(t)
	privs := map[string]cryptotypes.PrivKey{string(key.Key): keyPriv, string(second.Key): secondPriv}
	_, ownPriv := newMLDSA65Key(t)
	ownKey := ownPriv.PubKey()

	store := func(acc sdk.AccountI) sdk.AccAddress {
		app.AccountKeeper.SetAccount(ctx, acc)
		return acc.GetAddress()
	}
	withPubKey := func(pk cryptotypes.PubKey) sdk.AccAddress {
		acc := app.AccountKeeper.NewAccountWithAddress(ctx, sdk.AccAddress(pk.Address()))
		require.NoError(t, acc.SetPubKey(pk))
		return store(acc)
	}
	set := func(addr sdk.AccAddress, threshold uint32, keys ...types.AccountKey) error {
		msg := &types.MsgSetAccountKeys{Address: addr.String(), Threshold: threshold, Keys: keys}
		for _, key := range keys {
			proof, err := privs[string(key.Key)].Sign(types.AccountKeysProofBytes(ctx.ChainID(), msg.AccountKeys()))
			require.NoError(t, err)
			msg.Proofs = append(msg.Proofs, proof)
		}
		signed := types.WithTxMsgs(types.WithTxSigners(ctx, [][]byte{addr}), []sdk.Msg{msg})
		_, err := keeper.NewMsgServerImpl(k).SetAccountKeys(signed, msg)
		return err
	}

	noKey := store(app.AccountKeeper.NewAccountWithAddress(ctx, xionapp.RandomAccAddress()))
	smart := store(types.NewAbstractAccountFromAccount(app.AccountKeeper.NewAccountWithAddress(ctx, xionapp.RandomAccAddress())))
	secp := secp256k1.GenPrivKey().PubKey()
	for name, addr := range map[string]sdk.AccAddress{
		"an account that does not exist":       xionapp.RandomAccAddress(),
		"an account or contract without a key": noKey,
		"a smart account":                      smart,
		"a module account":                     app.AccountKeeper.GetModuleAccount(ctx, authtypes.FeeCollectorName).GetAddress(),
		"an ML-DSA-65 account":                 withPubKey(ownKey),
		"a multisig with an ML-DSA-65 member":  withPubKey(multisig.NewLegacyAminoPubKey(1, []cryptotypes.PubKey{secp, ownKey})),
	} {
		t.Run(name, func(t *testing.T) {
			require.ErrorIs(t, set(addr, 1, key), types.ErrAccountKeysNotAllowed)
			_, found := k.GetAccountKeys(ctx, addr)
			require.False(t, found)
		})
	}

	single := withPubKey(secp)
	require.ErrorIs(t, set(single, 1, key, second), types.ErrInvalidAccountKeys, "a single-key account registers one key")
	require.NoError(t, set(single, 1, key))

	// A proof is paid for before it is checked.
	other := withPubKey(secp256k1.GenPrivKey().PubKey())
	otherMsg := &types.MsgSetAccountKeys{Address: other.String(), Threshold: 1, Keys: []types.AccountKey{key}, Proofs: [][]byte{make([]byte, 3309)}}
	signed := types.WithTxMsgs(types.WithTxSigners(ctx, [][]byte{other}), []sdk.Msg{otherMsg}).WithGasMeter(storetypes.NewInfiniteGasMeter())
	readGas := storetypes.NewInfiniteGasMeter()
	_, found := k.GetAccountKeys(signed.WithGasMeter(readGas), other)
	require.False(t, found)
	_, err := keeper.NewMsgServerImpl(k).SetAccountKeys(signed, otherMsg)
	require.ErrorIs(t, err, types.ErrAccountKeyProof)
	require.Equal(t, readGas.GasConsumed()+types.AccountKeyProofGas, signed.GasMeter().GasConsumed())

	res, err := keeper.NewQueryServerImpl(k).AccountKeys(ctx, &types.QueryAccountKeysRequest{Address: single.String()})
	require.NoError(t, err)
	require.Equal(t, types.AccountKeys{Address: single.String(), Threshold: 1, Keys: []types.AccountKey{key}}, res.AccountKeys)
	_, err = keeper.NewQueryServerImpl(k).AccountKeys(ctx, &types.QueryAccountKeysRequest{Address: noKey.String()})
	require.Equal(t, codes.NotFound, status.Code(err))
	_, err = keeper.NewQueryServerImpl(k).AccountKeys(ctx, &types.QueryAccountKeysRequest{Address: "nope"})
	require.Equal(t, codes.InvalidArgument, status.Code(err))

	// Genesis applies the same rules.
	genesis := k.ExportGenesis(ctx)
	require.Len(t, genesis.AccountKeys, 1)
	genesis.AccountKeys[0].Address = noKey.String()
	require.Panics(t, func() { k.InitGenesis(ctx, genesis) })
}

// TestAccountKeysForAnte checks that the ante handler's read finds the same
// record as GetAccountKeys and leaves the transaction's gas alone.
func TestAccountKeysForAnte(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	k := app.AbstractAccountKeeper
	pk := secp256k1.GenPrivKey().PubKey()
	acc := app.AccountKeeper.NewAccountWithAddress(ctx, sdk.AccAddress(pk.Address()))
	require.NoError(t, acc.SetPubKey(pk))
	app.AccountKeeper.SetAccount(ctx, acc)
	key, _ := newMLDSA65Key(t)
	keys := types.AccountKeys{Address: acc.GetAddress().String(), Threshold: 1, Keys: []types.AccountKey{key}}
	require.NoError(t, k.SetAccountKeys(ctx, keys))

	// A meter with no gas left panics on any charge.
	ctx = ctx.WithGasMeter(storetypes.NewGasMeter(0))
	require.Panics(t, func() { k.GetAccountKeys(ctx, acc.GetAddress()) })
	got, found := k.AccountKeysForAnte(ctx, acc.GetAddress())
	require.True(t, found)
	require.Equal(t, keys, got)
	_, found = k.AccountKeysForAnte(ctx, xionapp.RandomAccAddress())
	require.False(t, found)
}

// The keeper's InitGenesis does not call GenesisState.Validate (the module's
// does), so SetAccountKeys itself must refuse a malformed record.
func TestInvalidAccountKeysAreNotStored(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	k := app.AbstractAccountKeeper
	pk := secp256k1.GenPrivKey().PubKey()
	acc := app.AccountKeeper.NewAccountWithAddress(ctx, sdk.AccAddress(pk.Address()))
	require.NoError(t, acc.SetPubKey(pk))
	app.AccountKeeper.SetAccount(ctx, acc)
	key, _ := newMLDSA65Key(t)
	key.Key = key.Key[1:]
	bad := types.AccountKeys{Address: acc.GetAddress().String(), Threshold: 1, Keys: []types.AccountKey{key}}
	require.ErrorIs(t, k.SetAccountKeys(ctx, bad), types.ErrInvalidAccountKeys)
	genesis := k.ExportGenesis(ctx)
	genesis.AccountKeys = []types.AccountKeys{bad}
	require.Panics(t, func() { k.InitGenesis(ctx, genesis) })
}

// A registered set never needs fewer signatures than the account's own key,
// counted through nested multisigs.
func TestSetAccountKeysMultisigThreshold(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	k := app.AbstractAccountKeeper
	single := func() cryptotypes.PubKey { return secp256k1.GenPrivKey().PubKey() }
	of := func(threshold int, members ...cryptotypes.PubKey) cryptotypes.PubKey {
		return multisig.NewLegacyAminoPubKey(threshold, members)
	}
	flat := func(threshold, members int) cryptotypes.PubKey {
		var pubs []cryptotypes.PubKey
		for range members {
			pubs = append(pubs, single())
		}
		return of(threshold, pubs...)
	}
	// raw builds what NewLegacyAminoPubKey refuses but a transaction can carry.
	raw := func(threshold uint32, members ...cryptotypes.PubKey) cryptotypes.PubKey {
		pk := &multisig.LegacyAminoPubKey{Threshold: threshold}
		for _, member := range members {
			packed, err := codectypes.NewAnyWithValue(member)
			require.NoError(t, err)
			pk.PubKeys = append(pk.PubKeys, packed)
		}
		return pk
	}
	nested := func(pk cryptotypes.PubKey, levels int) cryptotypes.PubKey {
		for range levels {
			pk = of(1, pk)
		}
		return pk
	}
	var keys []types.AccountKey
	for range types.MaxAccountKeys {
		key, _ := newMLDSA65Key(t)
		keys = append(keys, key)
	}

	for name, tc := range map[string]struct {
		pk     cryptotypes.PubKey
		needed uint32
	}{
		"1 of 1":                             {flat(1, 1), 1},
		"1 of 3":                             {flat(1, 3), 1},
		"2 of 3":                             {flat(2, 3), 2},
		"7 of 7":                             {flat(7, 7), 7},
		"1 of 1 holding a 2 of 2":            {of(1, flat(2, 2)), 2},
		"1 of 2, a key or a 2 of 2":          {of(1, flat(2, 2), single()), 1},
		"2 of 3, two keys and a 2 of 2":      {of(2, flat(2, 2), single(), single()), 2},
		"2 of 3, a key, a 2 of 2 and 3 of 3": {of(2, flat(3, 3), single(), flat(2, 2)), 3},
		"3 of 3, two keys and a 2 of 3":      {of(3, single(), flat(2, 3), single()), 4},
		"2 of 2 holding a 3 of 3 and 4 of 4": {of(2, flat(3, 3), flat(4, 4)), 7},
		// A member that can never sign does not lower the count.
		"1 of 2, a 2 of 1 or a 3 of 3":        {of(1, raw(2, single()), flat(3, 3)), 3},
		"1 of 2, no members or a 3 of 3":      {of(1, raw(1), flat(3, 3)), 3},
		"1 of 2, an eth key or a 3 of 3":      {of(1, secp256k1eth.GenPrivKey().PubKey(), flat(3, 3)), 3},
		"1 of 2, a truncated key or a 3 of 3": {of(1, &ed25519.PubKey{Key: make([]byte, 5)}, flat(3, 3)), 3},
		// Eight multisigs deep is the most that x/auth can store.
		"a 2 of 2 at the deepest level": {nested(flat(2, 2), 7), 2},
		"the same key twice":            {func() cryptotypes.PubKey { pk := single(); return of(2, pk, pk) }(), 2},
	} {
		t.Run(name, func(t *testing.T) {
			addr := sdk.AccAddress(tc.pk.Address())
			acc := app.AccountKeeper.NewAccountWithAddress(ctx, addr)
			require.NoError(t, acc.SetPubKey(tc.pk))
			app.AccountKeeper.SetAccount(ctx, acc)
			for threshold := uint32(1); threshold <= types.MaxAccountKeys; threshold++ {
				err := k.SetAccountKeys(ctx, types.AccountKeys{Address: addr.String(), Threshold: threshold, Keys: keys})
				if threshold < tc.needed {
					require.ErrorIs(t, err, types.ErrInvalidAccountKeys, "threshold %d", threshold)
				} else {
					require.NoError(t, err, "threshold %d", threshold)
				}
			}
		})
	}

	for name, tc := range map[string]struct {
		pk   cryptotypes.PubKey
		want string
	}{
		"8 of 8":                    {flat(8, 8), "needs 8 signatures, more than the 7 keys"},
		"2 of 2 holding two 4 of 4": {of(2, flat(4, 4), flat(4, 4)), "needs 8 signatures, more than the 7 keys"},
		"2 of 1":                    {raw(2, single()), "no signatures satisfy"},
	} {
		t.Run(name, func(t *testing.T) {
			addr := sdk.AccAddress(tc.pk.Address())
			acc := app.AccountKeeper.NewAccountWithAddress(ctx, addr)
			require.NoError(t, acc.SetPubKey(tc.pk))
			app.AccountKeeper.SetAccount(ctx, acc)
			err := k.SetAccountKeys(ctx, types.AccountKeys{Address: addr.String(), Threshold: types.MaxAccountKeys, Keys: keys})
			require.ErrorContains(t, err, tc.want)
			_, found := k.GetAccountKeys(ctx, addr)
			require.False(t, found)
		})
	}
}
