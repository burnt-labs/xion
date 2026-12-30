package keeper_test

import (
	"crypto/ecdh"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"os"
	"testing"
	"time"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	dcrsecp256k1 "github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/stretchr/testify/require"

	abci "github.com/cometbft/cometbft/abci/types"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	cmttypes "github.com/cometbft/cometbft/types"

	dbm "github.com/cosmos/cosmos-db"

	"cosmossdk.io/log/v2"

	"github.com/cosmos/cosmos-sdk/baseapp"
	"github.com/cosmos/cosmos-sdk/client/flags"
	"github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	"github.com/cosmos/cosmos-sdk/testutil/mock"
	simtestutil "github.com/cosmos/cosmos-sdk/testutil/sims"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/query"
	"github.com/cosmos/cosmos-sdk/types/tx/signing"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	xionapp "github.com/burnt-labs/xion/app"
	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
	"github.com/burnt-labs/xion/x/abstractaccount/keeper"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

const indexChainID = "testing"

// secp256k1Authenticator is the stored form of a Secp256K1 authenticator.
func secp256k1Authenticator(pub []byte) string {
	return fmt.Sprintf(`{"Secp256K1":{"pubkey":%q}}`, base64.StdEncoding.EncodeToString(pub))
}

func ed25519Authenticator(pub []byte) string {
	return fmt.Sprintf(`{"Ed25519":{"pubkey":%q}}`, base64.StdEncoding.EncodeToString(pub))
}

func lookupRef(t *testing.T, raw string) keeper.RefKey {
	t.Helper()
	ref, err := authenticator.LookupRefKey([]byte(raw))
	require.NoError(t, err)
	return ref
}

// accountsByAuthenticator runs the AccountsByAuthenticator query and returns
// the account/id pairs it answers.
func accountsByAuthenticator(t *testing.T, k keeper.Keeper, ctx sdk.Context, raw string) []types.AccountAuthenticatorRef {
	t.Helper()
	res, err := keeper.NewQueryServerImpl(k).AccountsByAuthenticator(ctx, &types.QueryAccountsByAuthenticatorRequest{Authenticator: []byte(raw)})
	require.NoError(t, err)
	return res.Accounts
}

func decompressSecp256k1(t *testing.T, compressed []byte) []byte {
	t.Helper()
	key, err := dcrsecp256k1.ParsePubKey(compressed)
	require.NoError(t, err)
	return key.SerializeUncompressed()
}

func ref(account sdk.AccAddress, id uint32) types.AccountAuthenticatorRef {
	return types.AccountAuthenticatorRef{Address: account.String(), AuthenticatorId: id}
}

// forwardKey is the account → authenticator index key of (account, id).
func forwardKey(account sdk.AccAddress, id uint8) []byte {
	key := append([]byte{}, types.KeyAccountAuthenticatorPrefix...)
	key = append(key, byte(len(account)))
	key = append(key, account...)
	return append(key, id)
}

// indexEntries returns every entry under the two index prefixes.
func indexEntries(t *testing.T, app *xionapp.WasmApp, ctx sdk.Context) map[string]string {
	t.Helper()
	entries := map[string]string{}
	store := ctx.KVStore(app.GetKey(types.StoreKey))
	for _, prefix := range [][]byte{types.KeyAuthenticatorIndexPrefix, types.KeyAccountAuthenticatorPrefix} {
		iter := storetypes.KVStorePrefixIterator(store, prefix)
		for ; iter.Valid(); iter.Next() {
			entries[string(iter.Key())] = string(iter.Value())
		}
		require.NoError(t, iter.Close())
	}
	return entries
}

// code55Registrar registers code 55 accounts on one app.
type code55Registrar struct {
	app    *xionapp.WasmApp
	codeID uint64
}

func newCode55Registrar(t *testing.T, app *xionapp.WasmApp, ctx sdk.Context) code55Registrar {
	t.Helper()
	wasm, err := os.ReadFile("testdata/account_code55.wasm")
	require.NoError(t, err)
	k := app.AbstractAccountKeeper
	codeID, _, err := k.ContractKeeper().Create(ctx, user, wasm, nil)
	require.NoError(t, err)
	params, err := types.NewParamsWithAddressDerivationHash(true, nil, types.DefaultMaxGas, types.DefaultMaxGas, addressDerivationHash)
	require.NoError(t, err)
	require.NoError(t, k.SetParams(ctx, params))
	return code55Registrar{app: app, codeID: codeID}
}

// register registers an account from sender with salt whose authenticator 0
// is priv's Secp256K1 key.
func (r code55Registrar) register(t *testing.T, ctx sdk.Context, sender sdk.AccAddress, salt string, priv cryptotypes.PrivKey) sdk.AccAddress {
	t.Helper()
	k := r.app.AbstractAccountKeeper
	predicted, err := k.PredictAccountAddress(ctx, sender, []byte(salt))
	require.NoError(t, err)
	sig, err := priv.Sign([]byte(predicted.String()))
	require.NoError(t, err)
	initMsg, err := json.Marshal(map[string]any{
		"authenticator": map[string]any{
			"Secp256K1": map[string]any{"id": 0, "pubkey": priv.PubKey().Bytes(), "signature": sig},
		},
	})
	require.NoError(t, err)
	res, err := keeper.NewMsgServerImpl(k).RegisterAccount(ctx, &types.MsgRegisterAccount{
		Sender: sender.String(),
		CodeID: r.codeID,
		Msg:    initMsg,
		Salt:   []byte(salt),
	})
	require.NoError(t, err)
	require.Equal(t, predicted.String(), res.Address)
	return predicted
}

func TestIndexRecordsRegisteredAccounts(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false).WithBlockTime(time.Unix(1_700_000_000, 0))
	k := app.AbstractAccountKeeper
	r := newCode55Registrar(t, app, ctx)

	priv := secp256k1.GenPrivKeyFromSecret([]byte("index key a"))
	a := r.register(t, ctx, user, "a", priv)
	b := r.register(t, ctx, user, "b", priv)
	otherPriv := secp256k1.GenPrivKeyFromSecret([]byte("index key c"))
	c := r.register(t, ctx, user, "c", otherPriv)

	stored := secp256k1Authenticator(priv.PubKey().Bytes())
	require.ElementsMatch(t, []types.AccountAuthenticatorRef{ref(a, 0), ref(b, 0)}, accountsByAuthenticator(t, k, ctx, stored))
	require.Equal(t, []types.AccountAuthenticatorRef{ref(c, 0)}, accountsByAuthenticator(t, k, ctx, secp256k1Authenticator(otherPriv.PubKey().Bytes())))

	// The uncompressed encoding of the same key finds the same accounts.
	uncompressed := decompressSecp256k1(t, priv.PubKey().Bytes())
	require.ElementsMatch(t, []types.AccountAuthenticatorRef{ref(a, 0), ref(b, 0)}, accountsByAuthenticator(t, k, ctx, secp256k1Authenticator(uncompressed)))

	// Every account's (registrar, salt) registry address is an index result
	// for its INIT authenticator.
	for salt, key := range map[string]cryptotypes.PrivKey{"a": priv, "b": priv, "c": otherPriv} {
		registered, found := k.GetAccountAddress(ctx, user, []byte(salt))
		require.True(t, found)
		require.Contains(t, accountsByAuthenticator(t, k, ctx, secp256k1Authenticator(key.PubKey().Bytes())), ref(registered, 0))
		require.True(t, k.HasAuthenticatorIndexEntry(ctx, lookupRef(t, secp256k1Authenticator(key.PubKey().Bytes())), registered, 0))
	}
	require.False(t, k.HasAuthenticatorIndexEntry(ctx, lookupRef(t, stored), c, 0))
	require.False(t, k.HasAuthenticatorIndexEntry(ctx, lookupRef(t, stored), nil, 0))
}

func TestIndexPaginatesAccounts(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false).WithBlockTime(time.Unix(1_700_000_000, 0))
	k := app.AbstractAccountKeeper
	r := newCode55Registrar(t, app, ctx)
	priv := secp256k1.GenPrivKeyFromSecret([]byte("shared key"))
	var accounts []types.AccountAuthenticatorRef
	for i := range 3 {
		accounts = append(accounts, ref(r.register(t, ctx, user, fmt.Sprintf("salt-%d", i), priv), 0))
	}

	qs := keeper.NewQueryServerImpl(k)
	var seen []types.AccountAuthenticatorRef
	var next []byte
	for {
		res, err := qs.AccountsByAuthenticator(ctx, &types.QueryAccountsByAuthenticatorRequest{
			Authenticator: []byte(secp256k1Authenticator(priv.PubKey().Bytes())),
			Pagination:    &query.PageRequest{Key: next, Limit: 2},
		})
		require.NoError(t, err)
		require.LessOrEqual(t, len(res.Accounts), 2)
		seen = append(seen, res.Accounts...)
		if next = res.Pagination.NextKey; next == nil {
			break
		}
	}
	require.ElementsMatch(t, accounts, seen)

	var visited []types.AccountAuthenticatorRef
	k.IterateAccountsByAuthenticator(ctx, lookupRef(t, secp256k1Authenticator(priv.PubKey().Bytes())), func(account sdk.AccAddress, id uint8) bool {
		visited = append(visited, ref(account, uint32(id)))
		return len(visited) == 2
	})
	require.Len(t, visited, 2, "iteration stops when the callback returns true")
}

// Any number of accounts can hold the same authenticator, so one request must
// not be able to read them all.
func TestAccountsByAuthenticatorBoundsPageSize(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false).WithBlockTime(time.Unix(1_700_000_000, 0))
	r := newCode55Registrar(t, app, ctx)
	priv := secp256k1.GenPrivKeyFromSecret([]byte("shared key"))
	for i := range 101 {
		r.register(t, ctx, user, fmt.Sprintf("salt-%d", i), priv)
	}
	lookup := func(page *query.PageRequest) (*types.QueryAccountsByAuthenticatorResponse, error) {
		return keeper.NewQueryServerImpl(app.AbstractAccountKeeper).AccountsByAuthenticator(ctx, &types.QueryAccountsByAuthenticatorRequest{
			Authenticator: []byte(secp256k1Authenticator(priv.PubKey().Bytes())),
			Pagination:    page,
		})
	}

	for name, page := range map[string]*query.PageRequest{"no pagination": nil, "no limit": {}, "the largest page": {Limit: 100}} {
		t.Run(name, func(t *testing.T) {
			res, err := lookup(page)
			require.NoError(t, err)
			require.Len(t, res.Accounts, 100)
			rest, err := lookup(&query.PageRequest{Key: res.Pagination.NextKey, Limit: 100})
			require.NoError(t, err)
			require.Len(t, rest.Accounts, 1)
			require.Nil(t, rest.Pagination.NextKey)
		})
	}
	for _, limit := range []uint64{101, math.MaxUint64} {
		_, err := lookup(&query.PageRequest{Limit: limit})
		require.ErrorIs(t, err, types.ErrInvalidAuthenticatorLookup)
	}
}

// Counting the accounts, or skipping to an offset, reads entries the page does
// not return, so a lookup does neither.
func TestAccountsByAuthenticatorReadsOnlyThePage(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false).WithBlockTime(time.Unix(1_700_000_000, 0))
	r := newCode55Registrar(t, app, ctx)
	priv := secp256k1.GenPrivKeyFromSecret([]byte("shared key"))
	for i := range 3 {
		r.register(t, ctx, user, fmt.Sprintf("salt-%d", i), priv)
	}
	lookup := func(page *query.PageRequest) (*types.QueryAccountsByAuthenticatorResponse, error) {
		return keeper.NewQueryServerImpl(app.AbstractAccountKeeper).AccountsByAuthenticator(ctx, &types.QueryAccountsByAuthenticatorRequest{
			Authenticator: []byte(secp256k1Authenticator(priv.PubKey().Bytes())),
			Pagination:    page,
		})
	}

	// query.Paginate counts every entry when the limit is zero.
	noLimit := &query.PageRequest{}
	for name, page := range map[string]*query.PageRequest{"no pagination": nil, "no limit": noLimit} {
		t.Run(name, func(t *testing.T) {
			res, err := lookup(page)
			require.NoError(t, err)
			require.Len(t, res.Accounts, 3)
			require.Zero(t, res.Pagination.Total)
		})
	}
	require.Equal(t, &query.PageRequest{}, noLimit, "the request is not modified")

	first, err := lookup(&query.PageRequest{Limit: 1})
	require.NoError(t, err)
	for name, page := range map[string]*query.PageRequest{
		"count":              {Limit: 1, CountTotal: true},
		"count with a key":   {Limit: 1, CountTotal: true, Key: first.Pagination.NextKey},
		"offset":             {Limit: 1, Offset: 1},
		"the largest offset": {Limit: 1, Offset: math.MaxUint64},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := lookup(page)
			require.ErrorIs(t, err, types.ErrInvalidAuthenticatorLookup)
		})
	}
}

func TestReconcileAccountIndexIsIdempotent(t *testing.T) {
	acc := registerCode55Account(t)
	k := acc.app.AbstractAccountKeeper
	before := indexEntries(t, acc.app, acc.ctx)
	require.Len(t, before, 2, "one reverse and one forward entry")

	require.NoError(t, k.ReconcileAccountIndex(acc.ctx, acc.address))
	require.NoError(t, k.ReconcileAccountIndex(acc.ctx, acc.address))
	require.Equal(t, before, indexEntries(t, acc.app, acc.ctx))

	// An account with no contract state and no entries: nothing to delete.
	require.NoError(t, k.ReconcileAccountIndex(acc.ctx, xionapp.RandomAccAddress()))
	require.Equal(t, before, indexEntries(t, acc.app, acc.ctx))
}

func TestReconcileAccountIndexFollowsTheContract(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	k := app.AbstractAccountKeeper
	account := xionapp.RandomAccAddress()
	first := secp256k1Authenticator(secp256k1.GenPrivKey().PubKey().Bytes())
	second := secp256k1Authenticator(secp256k1.GenPrivKey().PubKey().Bytes())
	jwt := `{"Jwt":{"aud":"aud-1","sub":"sub-1"}}`

	setContractAuthenticator(app, ctx, account, 0, first)
	setContractAuthenticator(app, ctx, account, 4, jwt)
	require.NoError(t, k.ReconcileAccountIndex(ctx, account))
	require.Equal(t, []types.AccountAuthenticatorRef{ref(account, 0)}, accountsByAuthenticator(t, k, ctx, first))
	require.Equal(t, []types.AccountAuthenticatorRef{ref(account, 4)}, accountsByAuthenticator(t, k, ctx, jwt))

	// Replacing id 0 moves its reverse entry to the new key.
	setContractAuthenticator(app, ctx, account, 0, second)
	require.NoError(t, k.ReconcileAccountIndex(ctx, account))
	require.Empty(t, accountsByAuthenticator(t, k, ctx, first))
	require.Equal(t, []types.AccountAuthenticatorRef{ref(account, 0)}, accountsByAuthenticator(t, k, ctx, second))

	// An entry that no longer parses leaves the index; the others stay.
	setContractAuthenticator(app, ctx, account, 0, `{"Secp256K1":{"pubkey":"AQI"}}`)
	require.NoError(t, k.ReconcileAccountIndex(ctx, account))
	require.Empty(t, accountsByAuthenticator(t, k, ctx, second))
	require.False(t, ctx.KVStore(app.GetKey(types.StoreKey)).Has(forwardKey(account, 0)))
	require.Equal(t, []types.AccountAuthenticatorRef{ref(account, 4)}, accountsByAuthenticator(t, k, ctx, jwt))

	// A malformed forward entry is dropped.
	store := ctx.KVStore(app.GetKey(types.StoreKey))
	store.Set(forwardKey(account, 9), []byte("short"))
	require.NoError(t, k.ReconcileAccountIndex(ctx, account))
	require.False(t, store.Has(forwardKey(account, 9)))
}

// TestIndexFindsSecp256R1KeysInEveryEncoding: an account that stores its
// P-256 key in compact form (0x05, the smaller y root) is found by the
// compressed, uncompressed and compact forms of that key, as the verifier
// treats all three as the same key.
func TestIndexFindsSecp256R1KeysInEveryEncoding(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	k := app.AbstractAccountKeeper
	account := xionapp.RandomAccAddress()

	priv, err := ecdh.P256().GenerateKey(nil)
	require.NoError(t, err)
	pub := priv.PublicKey().Bytes()
	curve := elliptic.P256()
	x := new(big.Int).SetBytes(pub[1:33])
	y := new(big.Int).SetBytes(pub[33:])
	if other := new(big.Int).Sub(curve.Params().P, y); other.Cmp(y) < 0 {
		y = other
	}
	compressed := elliptic.MarshalCompressed(curve, x, y)
	uncompressed := make([]byte, 65)
	uncompressed[0] = 0x04
	x.FillBytes(uncompressed[1:33])
	y.FillBytes(uncompressed[33:])
	compact := append([]byte{0x05}, compressed[1:]...)
	r1 := func(pub []byte) string {
		return fmt.Sprintf(`{"Secp256R1":{"pubkey":%q}}`, base64.StdEncoding.EncodeToString(pub))
	}

	setContractAuthenticator(app, ctx, account, 2, r1(compact))
	require.NoError(t, k.ReconcileAccountIndex(ctx, account))
	for name, pub := range map[string][]byte{"compressed": compressed, "uncompressed": uncompressed, "compact": compact} {
		require.Equal(t, []types.AccountAuthenticatorRef{ref(account, 2)}, accountsByAuthenticator(t, k, ctx, r1(pub)), name)
	}
}

func TestReconcileAccountIndexKeepsTheIndexOnUnreadableState(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	k := app.AbstractAccountKeeper
	account := xionapp.RandomAccAddress()
	stored := secp256k1Authenticator(secp256k1.GenPrivKey().PubKey().Bytes())
	setContractAuthenticator(app, ctx, account, 0, stored)
	require.NoError(t, k.ReconcileAccountIndex(ctx, account))
	before := indexEntries(t, app, ctx)

	setContractAuthenticator(app, ctx, account, 1, "")
	require.ErrorIs(t, k.ReconcileAccountIndex(ctx, account), types.ErrAuthenticatorState)
	require.Equal(t, before, indexEntries(t, app, ctx))

	require.Error(t, k.ReconcileAccountIndex(ctx, nil))
	require.Error(t, k.ReconcileAccountIndex(ctx, make(sdk.AccAddress, 256)))
}

func TestAccountsByAuthenticatorRejectsMalformedRequests(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	qs := keeper.NewQueryServerImpl(app.AbstractAccountKeeper)

	_, err := qs.AccountsByAuthenticator(ctx, nil)
	require.ErrorIs(t, err, types.ErrInvalidAuthenticatorLookup)
	for name, raw := range map[string][]byte{
		"empty":         nil,
		"too large":     make([]byte, 128*1024+1),
		"not json":      []byte("nope"),
		"unknown kind":  []byte(`{"Foo":{}}`),
		"bad passkey":   []byte(`{"Passkey":{"credential_id":"***"}}`),
		"missing field": []byte(`{"Secp256K1":{}}`),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := qs.AccountsByAuthenticator(ctx, &types.QueryAccountsByAuthenticatorRequest{Authenticator: raw})
			require.ErrorIs(t, err, types.ErrInvalidAuthenticatorLookup)
		})
	}
}

func TestAccountsByAuthenticatorReportsIndexCompleteness(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	k := app.AbstractAccountKeeper
	qs := keeper.NewQueryServerImpl(k)
	lookup := []byte(`{"Jwt":{"aud":"a","sub":"s"}}`)

	k.StartAuthenticatorIndexBackfill(ctx)
	res, err := qs.AccountsByAuthenticator(ctx, &types.QueryAccountsByAuthenticatorRequest{Authenticator: lookup})
	require.NoError(t, err)
	require.False(t, res.IndexComplete)
	status, err := qs.AuthenticatorIndexStatus(ctx, &types.QueryAuthenticatorIndexStatusRequest{})
	require.NoError(t, err)
	require.Equal(t, types.AuthenticatorIndexState_STATUS_RUNNING, status.State.Status)

	runBackfillToCompletion(t, k, ctx, 1000)
	res, err = qs.AccountsByAuthenticator(ctx, &types.QueryAccountsByAuthenticatorRequest{Authenticator: lookup})
	require.NoError(t, err)
	require.True(t, res.IndexComplete)
}

func TestIndexIgnoresMalformedReverseEntries(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	k := app.AbstractAccountKeeper
	raw := `{"Jwt":{"aud":"a","sub":"s"}}`
	r := lookupRef(t, raw)
	account := xionapp.RandomAccAddress()
	setContractAuthenticator(app, ctx, account, 2, raw)
	require.NoError(t, k.ReconcileAccountIndex(ctx, account))

	bad := append(append([]byte{}, types.KeyAuthenticatorIndexPrefix...), r[:]...)
	ctx.KVStore(app.GetKey(types.StoreKey)).Set(append(bad, 0x05, 0x01), []byte{})

	var visited []types.AccountAuthenticatorRef
	k.IterateAccountsByAuthenticator(ctx, r, func(account sdk.AccAddress, id uint8) bool {
		visited = append(visited, ref(account, uint32(id)))
		return false
	})
	require.Equal(t, []types.AccountAuthenticatorRef{ref(account, 2)}, visited)

	_, err := keeper.NewQueryServerImpl(k).AccountsByAuthenticator(ctx, &types.QueryAccountsByAuthenticatorRequest{Authenticator: []byte(raw)})
	require.ErrorIs(t, err, types.ErrAuthenticatorState)
}

// ---------------------- authenticator changes in blocks ----------------------

// indexChain runs transactions through FinalizeBlock, so the ante and post
// handlers run exactly as on a live chain.
type indexChain struct {
	t       *testing.T
	app     *xionapp.WasmApp
	vals    *cmttypes.ValidatorSet
	genTime time.Time
	height  int64
}

func newIndexChain(t *testing.T) *indexChain {
	t.Helper()
	gapp := xionapp.NewWasmApp(log.NewNopLogger(), dbm.NewMemDB(), true,
		simtestutil.AppOptionsMap{flags.FlagHome: t.TempDir()}, nil, baseapp.SetChainID(indexChainID))
	t.Cleanup(func() { require.NoError(t, gapp.Close()) })

	pv := mock.NewPV()
	pub, err := pv.GetPubKey()
	require.NoError(t, err)
	vals := cmttypes.NewValidatorSet([]*cmttypes.Validator{cmttypes.NewValidator(pub, 1)})

	funds := sdk.NewCoins(sdk.NewInt64Coin(sdk.DefaultBondDenom, 1_000_000_000_000))
	genesis, err := xionapp.GenesisStateWithValSet(gapp.AppCodec(), gapp.DefaultGenesis(), vals,
		[]authtypes.GenesisAccount{authtypes.NewBaseAccountWithAddress(user)},
		banktypes.Balance{Address: user.String(), Coins: funds})
	require.NoError(t, err)
	var aaGenesis types.GenesisState
	gapp.AppCodec().MustUnmarshalJSON(genesis[types.ModuleName], &aaGenesis)
	aaGenesis.Params, err = types.NewParamsWithAddressDerivationHash(true, nil, types.DefaultMaxGas, types.DefaultMaxGas, addressDerivationHash)
	require.NoError(t, err)
	genesis[types.ModuleName] = gapp.AppCodec().MustMarshalJSON(&aaGenesis)

	state, err := json.Marshal(genesis)
	require.NoError(t, err)
	c := &indexChain{t: t, app: gapp, vals: vals, genTime: time.Unix(1_800_000_000, 0).UTC()}
	_, err = gapp.InitChain(&abci.RequestInitChain{
		ChainId:         indexChainID,
		Time:            c.genTime,
		InitialHeight:   1,
		ConsensusParams: simtestutil.DefaultConsensusParams,
		AppStateBytes:   state,
	})
	require.NoError(t, err)
	c.finalize()
	return c
}

func (c *indexChain) finalize(txs ...[]byte) []*abci.ExecTxResult {
	c.t.Helper()
	c.height++
	res, err := c.app.FinalizeBlock(&abci.RequestFinalizeBlock{
		Height:             c.height,
		Time:               c.genTime.Add(time.Duration(c.height) * time.Second),
		Txs:                txs,
		NextValidatorsHash: c.vals.Hash(),
		ProposerAddress:    c.vals.Validators[0].Address,
	})
	require.NoError(c.t, err)
	require.Len(c.t, res.TxResults, len(txs))
	_, err = c.app.Commit()
	require.NoError(c.t, err)
	return res.TxResults
}

// setupContext writes straight to the committed stores, between blocks.
func (c *indexChain) setupContext() sdk.Context {
	return c.app.NewUncachedContext(false, cmtproto.Header{
		ChainID: indexChainID,
		Height:  c.height,
		Time:    c.genTime.Add(time.Duration(c.height) * time.Second),
	})
}

// signAA signs msgs as account with the credential of authenticator credID.
func (c *indexChain) signAA(account sdk.AccAddress, credID byte, priv cryptotypes.PrivKey, msgs ...sdk.Msg) []byte {
	c.t.Helper()
	ctx := c.app.NewContext(true)
	acc := c.app.AccountKeeper.GetAccount(ctx, account)
	require.NotNil(c.t, acc)
	txConfig := c.app.TxConfig()
	builder := txConfig.NewTxBuilder()
	require.NoError(c.t, builder.SetMsgs(msgs...))
	builder.SetGasLimit(5_000_000)
	sig := signing.SignatureV2{
		PubKey:   acc.GetPubKey(),
		Data:     &signing.SingleSignatureData{SignMode: signing.SignMode_SIGN_MODE_DIRECT},
		Sequence: acc.GetSequence(),
	}
	require.NoError(c.t, builder.SetSignatures(sig))
	signBytes, err := authsigning.GetSignBytesAdapter(ctx, txConfig.SignModeHandler(), signing.SignMode_SIGN_MODE_DIRECT,
		authsigning.SignerData{
			Address:       account.String(),
			ChainID:       indexChainID,
			AccountNumber: acc.GetAccountNumber(),
			Sequence:      acc.GetSequence(),
			PubKey:        acc.GetPubKey(),
		}, builder.GetTx())
	require.NoError(c.t, err)
	signature, err := priv.Sign(signBytes)
	require.NoError(c.t, err)
	sig.Data = &signing.SingleSignatureData{SignMode: signing.SignMode_SIGN_MODE_DIRECT, Signature: append([]byte{credID}, signature...)}
	require.NoError(c.t, builder.SetSignatures(sig))
	bz, err := txConfig.TxEncoder()(builder.GetTx())
	require.NoError(c.t, err)
	return bz
}

func executeSelf(t *testing.T, account sdk.AccAddress, msg any) *wasmtypes.MsgExecuteContract {
	t.Helper()
	bz, err := json.Marshal(msg)
	require.NoError(t, err)
	return &wasmtypes.MsgExecuteContract{Sender: account.String(), Contract: account.String(), Msg: bz}
}

func TestIndexFollowsAuthenticatorChangesInBlocks(t *testing.T) {
	c := newIndexChain(t)
	k := c.app.AbstractAccountKeeper

	setup := c.setupContext()
	r := newCode55Registrar(t, c.app, setup)
	secpKey := secp256k1.GenPrivKeyFromSecret([]byte("block key"))
	account := r.register(t, setup, user, "blocks", secpKey)
	c.finalize()

	secpStored := secp256k1Authenticator(secpKey.PubKey().Bytes())
	query := func(raw string) []types.AccountAuthenticatorRef {
		return accountsByAuthenticator(t, k, c.app.NewContext(true), raw)
	}
	require.Equal(t, []types.AccountAuthenticatorRef{ref(account, 0)}, query(secpStored))

	// add_auth_method: the contract checks the new key signed the account's address.
	edKey := ed25519.GenPrivKeyFromSecret([]byte("block ed25519 key"))
	digest := sha256.Sum256([]byte(account.String()))
	edSig, err := edKey.Sign(digest[:])
	require.NoError(t, err)
	add := executeSelf(t, account, map[string]any{"add_auth_method": map[string]any{"add_authenticator": map[string]any{
		"Ed25519": map[string]any{"id": 1, "pubkey": edKey.PubKey().Bytes(), "signature": edSig},
	}}})

	// A failing transaction leaves the index as it was.
	badAdd := executeSelf(t, account, map[string]any{"add_auth_method": map[string]any{"add_authenticator": map[string]any{
		"Ed25519": map[string]any{"id": 1, "pubkey": edKey.PubKey().Bytes(), "signature": make([]byte, 64)},
	}}})
	res := c.finalize(c.signAA(account, 0, secpKey, badAdd))
	require.NotZero(t, res[0].Code, res[0].Log)
	edStored := ed25519Authenticator(edKey.PubKey().Bytes())
	require.Empty(t, query(edStored))

	res = c.finalize(c.signAA(account, 0, secpKey, add))
	require.Zero(t, res[0].Code, res[0].Log)
	require.Equal(t, []types.AccountAuthenticatorRef{ref(account, 1)}, query(edStored))
	require.Equal(t, []types.AccountAuthenticatorRef{ref(account, 0)}, query(secpStored))

	res = c.finalize(c.signAA(account, 0, secpKey, executeSelf(t, account, map[string]any{"remove_auth_method": map[string]any{"id": 0}})))
	require.Zero(t, res[0].Code, res[0].Log)
	require.Empty(t, query(secpStored))
	ctx := c.app.NewContext(true)
	require.False(t, k.HasAuthenticatorIndexEntry(ctx, lookupRef(t, secpStored), account, 0))
	require.False(t, ctx.KVStore(c.app.GetKey(types.StoreKey)).Has(forwardKey(account, 0)))
	require.True(t, k.HasAuthenticatorIndexEntry(ctx, lookupRef(t, edStored), account, 1))
}
