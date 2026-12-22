package keeper_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	"github.com/stretchr/testify/require"

	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	"github.com/cosmos/cosmos-sdk/store/v2/prefix"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"

	xionapp "github.com/burnt-labs/xion/app"
	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
	"github.com/burnt-labs/xion/x/abstractaccount/keeper"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// code55Checksum is the checksum of the account code deployed as mainnet code
// 55, whose bytes are in testdata/account_code55.wasm.
const code55Checksum = "6fd7aa76aa9ed8e6f55d16093ee64611ccfb9743ac5a07b71ad4acb342af0ebf"

type code55Account struct {
	app      *xionapp.WasmApp
	ctx      sdk.Context
	codeID   uint64
	checksum []byte
	address  sdk.AccAddress
	pubKey   []byte
}

// registerCode55Account stores the code 55 account contract and registers an
// account on it whose authenticator 0 is a Secp256K1 key.
func registerCode55Account(t *testing.T) code55Account {
	t.Helper()

	wasm, err := os.ReadFile("testdata/account_code55.wasm")
	require.NoError(t, err)
	sum := sha256.Sum256(wasm)
	require.Equal(t, code55Checksum, hex.EncodeToString(sum[:]))

	app := xionapp.Setup(t)
	ctx := app.NewContext(false).WithBlockTime(time.Unix(1_700_000_000, 0))
	k := app.AbstractAccountKeeper

	codeID, checksum, err := k.ContractKeeper().Create(ctx, user, wasm, nil)
	require.NoError(t, err)
	require.Equal(t, sum[:], checksum)

	params, err := types.NewParamsWithAddressDerivationHash(true, nil, types.DefaultMaxGas, types.DefaultMaxGas, addressDerivationHash)
	require.NoError(t, err)
	require.NoError(t, k.SetParams(ctx, params))

	salt := []byte("native")
	predicted, err := k.PredictAccountAddress(ctx, user, salt)
	require.NoError(t, err)

	// The contract checks that the new key signed the account's address.
	priv := secp256k1.GenPrivKeyFromSecret([]byte("native verify"))
	pubKey := priv.PubKey().Bytes()
	sig, err := priv.Sign([]byte(predicted.String()))
	require.NoError(t, err)
	initMsg, err := json.Marshal(map[string]any{
		"authenticator": map[string]any{
			"Secp256K1": map[string]any{"id": 0, "pubkey": pubKey, "signature": sig},
		},
	})
	require.NoError(t, err)

	res, err := keeper.NewMsgServerImpl(k).RegisterAccount(ctx, &types.MsgRegisterAccount{
		Sender: user.String(),
		CodeID: codeID,
		Msg:    initMsg,
		Salt:   salt,
	})
	require.NoError(t, err)
	require.Equal(t, predicted.String(), res.Address)

	return code55Account{app: app, ctx: ctx, codeID: codeID, checksum: checksum, address: predicted, pubKey: pubKey}
}

// queryAuthenticatorByID returns the stored authenticator JSON through the
// contract's own AuthenticatorByID query: the query answers with a JSON
// string holding the base64 of the stored value.
func queryAuthenticatorByID(t *testing.T, acc code55Account, id uint8) []byte {
	t.Helper()
	req, err := json.Marshal(map[string]any{"authenticator_by_i_d": map[string]any{"id": id}})
	require.NoError(t, err)
	res, err := acc.app.WasmKeeper.QuerySmart(acc.ctx, acc.address, req)
	require.NoError(t, err)
	var encoded string
	require.NoError(t, json.Unmarshal(res, &encoded))
	raw, err := base64.StdEncoding.DecodeString(encoded)
	require.NoError(t, err)
	return raw
}

func TestContractAuthenticatorsMatchesTheContract(t *testing.T) {
	acc := registerCode55Account(t)
	k := acc.app.AbstractAccountKeeper

	entries, err := k.ContractAuthenticators(acc.ctx, acc.address)
	require.NoError(t, err)
	require.Len(t, entries, 1)

	fromContract := queryAuthenticatorByID(t, acc, 0)
	require.Equal(t, fromContract, entries[0])

	_, single, found := k.ContractAuthenticator(acc.ctx, acc.address, 0)
	require.True(t, found)
	require.Equal(t, fromContract, single)
}

func TestContractAuthenticatorsChargesGas(t *testing.T) {
	acc := registerCode55Account(t)
	before := acc.ctx.GasMeter().GasConsumed()
	_, err := acc.app.AbstractAccountKeeper.ContractAuthenticators(acc.ctx, acc.address)
	require.NoError(t, err)
	require.Greater(t, acc.ctx.GasMeter().GasConsumed(), before)
}

func TestContractAuthenticatorsReadsOnlyTheMap(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	k := app.AbstractAccountKeeper
	account := xionapp.RandomAccAddress()

	entries, err := k.ContractAuthenticators(ctx, account)
	require.NoError(t, err)
	require.Empty(t, entries, "an address with no contract state has no authenticators")

	store := prefix.NewStore(ctx.KVStore(app.GetKey(wasmtypes.StoreKey)), wasmtypes.GetContractStorePrefix(account))
	store.Set(append([]byte{0x00, 0x01, 'a'}, 0x00), []byte(`"before the map"`))
	setContractAuthenticator(app, ctx, account, 0, `{"Secp256K1":{"pubkey":"AQID"}}`)
	setContractAuthenticator(app, ctx, account, 7, `{"Jwt":{"aud":"a","sub":"s"}}`)
	store.Set([]byte("contract_info"), []byte(`{"contract":"account"}`))

	entries, err = k.ContractAuthenticators(ctx, account)
	require.NoError(t, err)
	require.Equal(t, map[uint8][]byte{
		0: []byte(`{"Secp256K1":{"pubkey":"AQID"}}`),
		7: []byte(`{"Jwt":{"aud":"a","sub":"s"}}`),
	}, entries)
}

// setOtherContractState writes n keys of other contract state that sort before
// the authenticators map, and n that sort after it.
func setOtherContractState(app *xionapp.WasmApp, ctx sdk.Context, account sdk.AccAddress, n int) {
	store := prefix.NewStore(ctx.KVStore(app.GetKey(wasmtypes.StoreKey)), wasmtypes.GetContractStorePrefix(account))
	for i := range n {
		store.Set(fmt.Appendf([]byte{0x00, 0x01, 'a'}, "%08d", i), []byte("before the map"))
		store.Set(fmt.Appendf(nil, "zz%08d", i), []byte("after the map"))
	}
}

// The gas meter charges every key the read touches, so equal gas means equal
// reads.
func TestContractAuthenticatorsReadsDoNotGrowWithOtherState(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	account := xionapp.RandomAccAddress()
	setContractAuthenticator(app, ctx, account, 0, `{"Secp256K1":{"pubkey":"AQID"}}`)
	setContractAuthenticator(app, ctx, account, 255, `{"Jwt":{"aud":"a","sub":"s"}}`)

	read := func() (map[uint8][]byte, storetypes.Gas) {
		ctx := ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		entries, err := app.AbstractAccountKeeper.ContractAuthenticators(ctx, account)
		require.NoError(t, err)
		return entries, ctx.GasMeter().GasConsumed()
	}
	alone, gasAlone := read()
	require.Len(t, alone, 2)
	require.NotZero(t, gasAlone)

	setOtherContractState(app, ctx, account, 20_000)
	entries, gas := read()
	require.Equal(t, alone, entries)
	require.Equal(t, gasAlone, gas)
}

func TestContractAuthenticatorsReadsAFullMap(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	k := app.AbstractAccountKeeper
	account := xionapp.RandomAccAddress()
	for id := range 256 {
		setContractAuthenticator(app, ctx, account, uint8(id), fmt.Sprintf(`{"Jwt":{"aud":"a","sub":"%d"}}`, id))
	}
	entries, err := k.ContractAuthenticators(ctx, account)
	require.NoError(t, err)
	require.Len(t, entries, 256)
	require.Equal(t, `{"Jwt":{"aud":"a","sub":"255"}}`, string(entries[255]))

	// A key after the last id is malformed, and is still reported.
	store := prefix.NewStore(ctx.KVStore(app.GetKey(wasmtypes.StoreKey)), wasmtypes.GetContractStorePrefix(account))
	store.Set(append(keeper.ContractAuthenticatorKey(255), 0x00), []byte(`{}`))
	entries, err = k.ContractAuthenticators(ctx, account)
	require.ErrorIs(t, err, types.ErrAuthenticatorState)
	require.ErrorContains(t, err, "has 18 bytes, expected 17")
	require.Nil(t, entries)

	// However many follow, the read stops at the first.
	readGas := func() storetypes.Gas {
		ctx := ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		_, err := k.ContractAuthenticators(ctx, account)
		require.ErrorIs(t, err, types.ErrAuthenticatorState)
		return ctx.GasMeter().GasConsumed()
	}
	gas := readGas()
	for i := range 1_000 {
		store.Set(fmt.Appendf(keeper.ContractAuthenticatorKey(255), "%08d", i), []byte(`{}`))
	}
	require.Equal(t, gas, readGas())
}

func TestContractAuthenticatorsRejectsMalformedEntries(t *testing.T) {
	for name, entry := range map[string]struct {
		key   []byte
		value []byte
	}{
		"key longer than one id byte": {append(keeper.ContractAuthenticatorKey(1), 0x00), []byte(`{}`)},
		"key without an id byte":      {keeper.ContractAuthenticatorKey(0)[:len(keeper.ContractAuthenticatorKey(0))-1], []byte(`{}`)},
		"empty value":                 {keeper.ContractAuthenticatorKey(2), []byte{}},
	} {
		t.Run(name, func(t *testing.T) {
			app := xionapp.Setup(t)
			ctx := app.NewContext(false)
			account := xionapp.RandomAccAddress()
			setContractAuthenticator(app, ctx, account, 0, `{"Secp256K1":{"pubkey":"AQID"}}`)
			store := prefix.NewStore(ctx.KVStore(app.GetKey(wasmtypes.StoreKey)), wasmtypes.GetContractStorePrefix(account))
			store.Set(entry.key, entry.value)

			entries, err := app.AbstractAccountKeeper.ContractAuthenticators(ctx, account)
			require.ErrorIs(t, err, types.ErrAuthenticatorState)
			require.Nil(t, entries)
		})
	}
}

func TestAccountCodeChecksum(t *testing.T) {
	acc := registerCode55Account(t)
	k := acc.app.AbstractAccountKeeper

	codeID, checksum, ok := k.AccountCodeChecksum(acc.ctx, acc.address)
	require.True(t, ok)
	require.Equal(t, acc.codeID, codeID)
	require.Equal(t, acc.checksum, checksum)
	require.Equal(t, code55Checksum, hex.EncodeToString(checksum))

	profile, ok := authenticator.ProfileForChecksum(checksum)
	require.True(t, ok)
	require.Equal(t, "mainnet-55", profile.Name)

	codeID, checksum, ok = k.AccountCodeChecksum(acc.ctx, xionapp.RandomAccAddress())
	require.False(t, ok)
	require.Zero(t, codeID)
	require.Nil(t, checksum)
}

func TestNativeLookup(t *testing.T) {
	acc := registerCode55Account(t)
	k := acc.app.AbstractAccountKeeper
	lookup := k.NativeLookup(acc.ctx, acc.address)

	a, found, err := lookup(0)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, types.AuthenticatorSecp256K1, a.Kind)
	require.Equal(t, acc.pubKey, a.PubKey)

	_, found, err = lookup(1)
	require.NoError(t, err)
	require.False(t, found)

	setContractAuthenticator(acc.app, acc.ctx, acc.address, 2, `{"Secp256K1":{"pubkey":"AQI"}}`)
	_, found, err = lookup(2)
	require.True(t, found)
	require.ErrorIs(t, err, types.ErrAuthenticatorState)
}
