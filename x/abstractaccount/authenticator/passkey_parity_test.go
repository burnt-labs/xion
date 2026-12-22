package authenticator_test

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	abci "github.com/cometbft/cometbft/abci/types"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"

	sdkmath "cosmossdk.io/math"

	"github.com/cosmos/cosmos-sdk/client"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/bech32"
	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	"github.com/burnt-labs/xion/internal/webauthntest"
	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
	"github.com/burnt-labs/xion/x/abstractaccount/internal/parity"
	minttypes "github.com/burnt-labs/xion/x/mint/types"
	xiontypes "github.com/burnt-labs/xion/x/xion/types"
)

// passkeyNativeVerdict runs native verification for c: profile by checksum,
// authenticator from lookup, the case's sign mode.
func passkeyNativeVerdict(ctx sdk.Context, c parity.Case, lookup authenticator.Lookup, reg *authenticator.Registry) authenticator.Verdict {
	account, err := sdk.AccAddressFromBech32(c.Account)
	if err != nil {
		return authenticator.Verdict{Outcome: authenticator.OutcomeReject}
	}
	checksum, err := hex.DecodeString(c.CodeChecksum)
	if err != nil {
		return authenticator.Verdict{Outcome: authenticator.OutcomeReject}
	}
	profile, ok := authenticator.ProfileForChecksum(checksum)
	if !ok {
		return authenticator.Verdict{Outcome: authenticator.OutcomeReject, Reason: authenticator.ReasonUnknownCode}
	}
	mode := signingtypes.SignMode_SIGN_MODE_DIRECT
	if c.SignMode != "" {
		mode = signingtypes.SignMode(signingtypes.SignMode_value[c.SignMode])
	}
	return authenticator.VerifyBeforeTx(authenticator.Input{
		Ctx:       ctx,
		Account:   account,
		Profile:   profile,
		SignMode:  mode,
		SignBytes: c.SignBytes,
		Cred:      c.CredBytes,
	}, lookup, reg)
}

// passkeyCaseLookup serves the authenticators a case carries.
func passkeyCaseLookup(c parity.Case) authenticator.Lookup {
	return func(id uint8) (authenticator.Authenticator, bool, error) {
		raw, ok := c.Authenticators[fmt.Sprint(id)]
		if !ok {
			return authenticator.Authenticator{}, false, nil
		}
		a, err := authenticator.Parse(raw)
		return a, true, err
	}
}

func TestPasskeyParity(t *testing.T) {
	cases := parity.LoadCorpus(t, "Passkey", "synthetic", "mainnet", "testnet")
	require.NotEmpty(t, cases)
	h := parity.New(t, cases)
	reg := authenticator.NewRegistry(authenticator.Deps{})
	h.Run(t, cases, func(ctx sdk.Context, c parity.Case) bool {
		account := sdk.MustAccAddressFromBech32(c.Account)
		v := passkeyNativeVerdict(ctx, c, h.App.AbstractAccountKeeper.NativeLookup(ctx, account), reg)
		return v.Outcome == authenticator.OutcomeAccept
	})
}

// A passkey account's MsgSend runs through the whole ante chain, the message
// and the post handler. The contract and native verification agree on its
// sign bytes on every deployed code, and the gas used is logged per code.
func TestPasskeyAccountMsgSend(t *testing.T) {
	const rp = "https://xion.test"
	wa := webauthntest.NewES256(t, []byte("passkey msgsend"))
	stored, err := json.Marshal(map[string]any{"Passkey": map[string]any{"url": rp, "passkey": wa.Credential()}})
	require.NoError(t, err)

	manifest, err := parity.LoadManifest(filepath.Join(parity.PackageDir(), "testdata", "wasm"))
	require.NoError(t, err)
	sort.Slice(manifest, func(i, j int) bool { return manifest[i].File < manifest[j].File })

	cases := make([]parity.Case, 0, len(manifest))
	for _, m := range manifest {
		account, err := bech32.ConvertAndEncode("xion", []byte(m.SHA256[:32]))
		require.NoError(t, err)
		cases = append(cases, parity.Case{
			ID:             "msgsend/" + m.File,
			Network:        "synthetic",
			CodeChecksum:   m.SHA256,
			Account:        account,
			Authenticators: map[string]json.RawMessage{"0": stored},
			BlockTime:      time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			SignMode:       signingtypes.SignMode_SIGN_MODE_DIRECT.String(),
			Expect:         parity.ExpectAccept,
			Kind:           "Passkey",
			Source:         "synthetic:passkey_parity_test/msgsend",
		})
	}
	h := parity.New(t, cases)
	app := h.App
	txConfig := app.TxConfig()
	reg := authenticator.NewRegistry(authenticator.Deps{})
	recipient := sdk.AccAddress("passkey-msgsend-recv")
	amount := sdk.NewCoins(sdk.NewCoin(sdk.DefaultBondDenom, sdkmath.NewInt(1)))

	// fund the accounts and commit them with the imported contracts
	for _, c := range cases {
		coins := sdk.NewCoins(sdk.NewCoin(sdk.DefaultBondDenom, sdkmath.NewInt(1_000_000)))
		require.NoError(t, app.BankKeeper.MintCoins(h.Ctx, minttypes.ModuleName, coins))
		require.NoError(t, app.BankKeeper.SendCoinsFromModuleToAccount(h.Ctx, minttypes.ModuleName, sdk.MustAccAddressFromBech32(c.Account), coins))
	}
	cms, ok := h.Ctx.MultiStore().(storetypes.CacheMultiStore)
	require.True(t, ok)
	cms.Write()
	_, err = app.Commit()
	require.NoError(t, err)

	header := cmtproto.Header{Height: app.LastBlockHeight() + 1, Time: time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC), ChainID: app.ChainID()}
	ctx := app.NewUncachedContext(false, header).WithChainID(header.ChainID)

	// unsignedTx builds the MsgSend of case c with an empty DIRECT signature
	// for the account's current sequence.
	unsignedTx := func(ctx sdk.Context, c parity.Case) (client.TxBuilder, signingtypes.SignatureV2, []byte) {
		sender := sdk.MustAccAddressFromBech32(c.Account)
		acc := app.AccountKeeper.GetAccount(ctx, sender)
		require.NotNil(t, acc)
		builder := txConfig.NewTxBuilder()
		require.NoError(t, builder.SetMsgs(banktypes.NewMsgSend(sender, recipient, amount)))
		builder.SetGasLimit(2_000_000)
		sig := signingtypes.SignatureV2{
			PubKey:   acc.GetPubKey(),
			Data:     &signingtypes.SingleSignatureData{SignMode: signingtypes.SignMode_SIGN_MODE_DIRECT},
			Sequence: acc.GetSequence(),
		}
		require.NoError(t, builder.SetSignatures(sig))
		signBytes, err := authsigning.GetSignBytesAdapter(ctx, txConfig.SignModeHandler(), signingtypes.SignMode_SIGN_MODE_DIRECT,
			authsigning.SignerData{
				ChainID:       ctx.ChainID(),
				AccountNumber: acc.GetAccountNumber(),
				Sequence:      acc.GetSequence(),
				PubKey:        acc.GetPubKey(),
				Address:       sender.String(),
			}, builder.GetTx())
		require.NoError(t, err)
		return builder, sig, signBytes
	}

	txs := make([][]byte, len(cases))
	verdicts := make([]authenticator.Verdict, len(cases))
	charges := make([]uint64, len(cases))
	for i, c := range cases {
		builder, sig, signBytes := unsignedTx(ctx, c)
		assertion := wa.Assertion(authenticator.PasskeyChallenge(signBytes), rp, nil)
		cred := append([]byte{0}, assertion...)
		sig.Data = &signingtypes.SingleSignatureData{SignMode: signingtypes.SignMode_SIGN_MODE_DIRECT, Signature: cred}
		require.NoError(t, builder.SetSignatures(sig))
		var err error
		txs[i], err = txConfig.TxEncoder()(builder.GetTx())
		require.NoError(t, err)

		nativeCase := c
		nativeCase.SignBytes, nativeCase.CredBytes = signBytes, cred
		nativeCtx, _ := ctx.CacheContext()
		sender := sdk.MustAccAddressFromBech32(c.Account)
		verdicts[i] = passkeyNativeVerdict(nativeCtx, nativeCase, app.AbstractAccountKeeper.NativeLookup(nativeCtx, sender), reg)
		charges[i] = xiontypes.WebAuthnVerifyGas(len(assertion), len(wa.Credential()))
	}

	res, err := app.FinalizeBlock(&abci.RequestFinalizeBlock{Height: header.Height, Time: header.Time, Txs: txs})
	require.NoError(t, err)
	require.Len(t, res.TxResults, len(txs))
	_, err = app.Commit()
	require.NoError(t, err)

	// Clients simulate before signing. Simulation skips the contract's
	// credential check, so neither the check nor its charge is in the estimate.
	simulated := make([]uint64, len(cases))
	for i, c := range cases {
		builder, sig, _ := unsignedTx(app.NewContext(true).WithChainID(header.ChainID), c)
		sig.Data = &signingtypes.SingleSignatureData{SignMode: signingtypes.SignMode_SIGN_MODE_DIRECT, Signature: make([]byte, 65)}
		require.NoError(t, builder.SetSignatures(sig))
		bz, err := txConfig.TxEncoder()(builder.GetTx())
		require.NoError(t, err)
		gasInfo, _, err := app.Simulate(bz)
		if err == nil {
			simulated[i] = gasInfo.GasUsed
		}
	}

	for i, c := range cases {
		m := manifest[i]
		checksum, err := hex.DecodeString(c.CodeChecksum)
		require.NoError(t, err)
		profile, ok := authenticator.ProfileForChecksum(checksum)
		require.True(t, ok, m.File)
		result := res.TxResults[i]
		if profile.PasskeyDisabled {
			require.NotZero(t, result.Code, m.File)
			require.Equal(t, authenticator.OutcomeReject, verdicts[i].Outcome, m.File)
			t.Logf("%s: contract refuses passkeys (gas_used=%d); native %s", m.File, result.GasUsed, verdicts[i].Reason)
			continue
		}
		require.Zero(t, result.Code, "%s: %s", m.File, result.Log)
		require.Equal(t, authenticator.OutcomeAccept, verdicts[i].Outcome, "%s: %s", m.File, verdicts[i].Reason)
		require.Equal(t, charges[i], verdicts[i].Gas, m.File)
		require.NotZero(t, simulated[i], m.File)
		require.Greater(t, uint64(result.GasUsed), simulated[i]+charges[i], m.File)
		t.Logf("%s: passkey MsgSend gas_used=%d simulated=%d (verify charge %d)", m.File, result.GasUsed, simulated[i], charges[i])
	}
}
