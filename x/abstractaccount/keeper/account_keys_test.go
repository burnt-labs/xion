package keeper_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cosmos/cosmos-sdk/crypto/keys/mldsa65"
	"github.com/cosmos/cosmos-sdk/crypto/keys/multisig"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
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
