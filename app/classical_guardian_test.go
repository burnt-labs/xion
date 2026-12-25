package app

import (
	"encoding/json"
	"math/rand"
	"testing"
	"time"

	wasmtestdata "github.com/CosmWasm/wasmd/x/wasm/keeper/testdata"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	"github.com/stretchr/testify/require"

	abci "github.com/cometbft/cometbft/abci/types"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	cmttypes "github.com/cometbft/cometbft/types"

	dbm "github.com/cosmos/cosmos-db"

	"cosmossdk.io/log/v2"
	"cosmossdk.io/math"

	"github.com/cosmos/cosmos-sdk/client/flags"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/mldsa65"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	"github.com/cosmos/cosmos-sdk/testutil/mock"
	simtestutil "github.com/cosmos/cosmos-sdk/testutil/sims"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	"github.com/cosmos/cosmos-sdk/x/authz"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	aatypes "github.com/burnt-labs/xion/x/abstractaccount/types"
	globalfeetypes "github.com/burnt-labs/xion/x/globalfee/types"
)

// TestGuardianApprovalThroughAuthzIsRejected runs guardian approvals through
// FinalizeBlock, so the signers the ante handler records reach the message
// server exactly as on a live chain. A 1-of-1 ML-DSA-65 guardian has granted a
// secp256k1 account a GenericAuthorization for MsgGuardianApprove. The
// grantee's MsgExec of the guardian's approval must fail and leave the policy
// ALLOWED. So must a contract that holds the same grant, although the guardian
// signs the call to it. The guardian's own signed approval must apply it.
func TestGuardianApprovalThroughAuthzIsRejected(t *testing.T) {
	genTime := time.Unix(1_800_000_000, 0).UTC()
	gapp := NewWasmApp(log.NewNopLogger(), dbm.NewMemDB(), true,
		simtestutil.AppOptionsMap{flags.FlagHome: t.TempDir()}, nil,
		blockGasMeterTestOptions(t)...)
	t.Cleanup(func() { require.NoError(t, gapp.Close()) })

	granteePriv := secp256k1.GenPrivKey()
	grantee := sdk.AccAddress(granteePriv.PubKey().Address())
	guardianKey, err := mldsa65.GenPrivKey()
	require.NoError(t, err)
	guardianPriv := &guardianKey
	guardian := sdk.AccAddress(guardianPriv.PubKey().Address())

	pv := mock.NewPV()
	pub, err := pv.GetPubKey()
	require.NoError(t, err)
	validator := cmttypes.NewValidator(pub, 1)
	vals := cmttypes.NewValidatorSet([]*cmttypes.Validator{validator})

	funds := sdk.NewCoins(sdk.NewInt64Coin("stake", 1_000_000_000_000))
	genesis, err := GenesisStateWithValSet(gapp.AppCodec(), gapp.DefaultGenesis(), vals,
		[]authtypes.GenesisAccount{
			authtypes.NewBaseAccount(grantee, granteePriv.PubKey(), 0, 0),
			authtypes.NewBaseAccount(guardian, guardianPriv.PubKey(), 1, 0),
		},
		banktypes.Balance{Address: grantee.String(), Coins: funds},
		banktypes.Balance{Address: guardian.String(), Coins: funds})
	require.NoError(t, err)

	feeGenesis := globalfeetypes.DefaultGenesisState()
	feeGenesis.Params.MinimumGasPrices = sdk.NewDecCoins(sdk.NewDecCoinFromDec("stake", math.LegacyMustNewDecFromStr("0.025")))
	genesis[globalfeetypes.ModuleName] = gapp.AppCodec().MustMarshalJSON(feeGenesis)

	var aaGenesis aatypes.GenesisState
	gapp.AppCodec().MustUnmarshalJSON(genesis[aatypes.ModuleName], &aaGenesis)
	aaGenesis.GuardianSet = &aatypes.GuardianSet{Guardians: []string{guardian.String()}, Threshold: 1, ApprovalTtl: time.Hour}
	genesis[aatypes.ModuleName] = gapp.AppCodec().MustMarshalJSON(&aaGenesis)

	authorization, err := codectypes.NewAnyWithValue(authz.NewGenericAuthorization(sdk.MsgTypeURL(&aatypes.MsgGuardianApprove{})))
	require.NoError(t, err)
	grantExpiry := genTime.Add(24 * time.Hour)
	genesis[authz.ModuleName] = gapp.AppCodec().MustMarshalJSON(&authz.GenesisState{
		Authorization: []authz.GrantAuthorization{{
			Granter:       guardian.String(),
			Grantee:       grantee.String(),
			Authorization: authorization,
			Expiration:    &grantExpiry,
		}},
	})

	state, err := json.Marshal(genesis)
	require.NoError(t, err)
	_, err = gapp.InitChain(&abci.RequestInitChain{
		ChainId:         "testing",
		Time:            genTime,
		InitialHeight:   1,
		ConsensusParams: simtestutil.DefaultConsensusParams,
		AppStateBytes:   state,
		Validators:      []abci.ValidatorUpdate{},
	})
	require.NoError(t, err)

	height := int64(0)
	finalize := func(txs ...[]byte) *abci.ResponseFinalizeBlock {
		t.Helper()
		height++
		res, err := gapp.FinalizeBlock(&abci.RequestFinalizeBlock{
			Height:             height,
			Time:               genTime.Add(time.Duration(height) * time.Second),
			Txs:                txs,
			NextValidatorsHash: vals.Hash(),
			ProposerAddress:    validator.Address,
		})
		require.NoError(t, err)
		require.Len(t, res.TxResults, len(txs))
		_, err = gapp.Commit()
		require.NoError(t, err)
		return res
	}
	finalize()

	sign := func(msg sdk.Msg, signer sdk.AccAddress, priv cryptotypes.PrivKey) []byte {
		t.Helper()
		acc := gapp.AccountKeeper.GetAccount(gapp.NewContext(true), signer)
		require.NotNil(t, acc)
		tx, err := simtestutil.GenSignedMockTx(rand.New(rand.NewSource(height)), gapp.TxConfig(), []sdk.Msg{msg},
			sdk.NewCoins(sdk.NewInt64Coin("stake", 50_000)), 2_000_000, "testing",
			[]uint64{acc.GetAccountNumber()}, []uint64{acc.GetSequence()}, priv)
		require.NoError(t, err)
		bz, err := gapp.TxConfig().TxEncoder()(tx)
		require.NoError(t, err)
		return bz
	}
	policy := func() aatypes.ClassicalPolicy {
		return gapp.AbstractAccountKeeper.GetClassicalPolicy(gapp.NewContext(true))
	}
	frozenBoth := aatypes.ClassicalPolicy{SmartAccounts: aatypes.CLASSICAL_MODE_FROZEN, BaseAccounts: aatypes.CLASSICAL_MODE_FROZEN}
	approval := &aatypes.MsgGuardianApprove{Guardian: guardian.String(), Target: frozenBoth}

	exec := authz.NewMsgExec(grantee, []sdk.Msg{approval})
	res := finalize(sign(&exec, grantee, granteePriv))
	require.Equal(t, aatypes.ModuleName, res.TxResults[0].Codespace, res.TxResults[0].Log)
	require.Equal(t, aatypes.ErrGuardianNotTxSigner.ABCICode(), res.TxResults[0].Code, res.TxResults[0].Log)
	require.Equal(t, aatypes.DefaultClassicalPolicy(), policy())

	// The guardian signs a call to a contract, which executes the grant.
	ctx := sdk.NewContext(gapp.CommitMultiStore(), cmtproto.Header{Height: height, Time: genTime}, false, log.NewNopLogger())
	codeID, _, err := gapp.ContractKeeper.Create(ctx, guardian, wasmtestdata.ReflectContractWasm(), nil)
	require.NoError(t, err)
	contract, _, err := gapp.ContractKeeper.Instantiate(ctx, codeID, guardian, nil, []byte(`{}`), "reflect", nil)
	require.NoError(t, err)
	require.NoError(t, gapp.AuthzKeeper.SaveGrant(ctx, contract, guardian,
		authz.NewGenericAuthorization(sdk.MsgTypeURL(approval)), &grantExpiry))
	exec = authz.NewMsgExec(contract, []sdk.Msg{approval})
	value, err := exec.Marshal()
	require.NoError(t, err)
	reflect, err := json.Marshal(map[string]any{"reflect_msg": map[string]any{"msgs": []any{
		map[string]any{"any": map[string]any{"type_url": sdk.MsgTypeURL(&exec), "value": value}},
	}}})
	require.NoError(t, err)
	res = finalize(sign(&wasmtypes.MsgExecuteContract{Sender: guardian.String(), Contract: contract.String(), Msg: reflect}, guardian, guardianPriv))
	require.Equal(t, aatypes.ModuleName, res.TxResults[0].Codespace, res.TxResults[0].Log)
	require.Equal(t, aatypes.ErrGuardianNotTxSigner.ABCICode(), res.TxResults[0].Code, res.TxResults[0].Log)
	require.Equal(t, aatypes.DefaultClassicalPolicy(), policy())

	// So does the guardian's own MsgExec.
	exec = authz.NewMsgExec(guardian, []sdk.Msg{approval})
	res = finalize(sign(&exec, guardian, guardianPriv))
	require.Equal(t, aatypes.ErrGuardianNotTxSigner.ABCICode(), res.TxResults[0].Code, res.TxResults[0].Log)
	require.Equal(t, aatypes.DefaultClassicalPolicy(), policy())

	res = finalize(sign(approval, guardian, guardianPriv))
	require.Zero(t, res.TxResults[0].Code, res.TxResults[0].Log)
	require.Equal(t, frozenBoth, policy())
}
