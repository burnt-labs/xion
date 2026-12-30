package abstractaccount

import (
	"cosmossdk.io/errors"

	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	txsigning "github.com/cosmos/cosmos-sdk/types/tx/signing"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// recordTxSigners records the transaction's signers in ctx (types.WithTxSigners)
// so that MsgGuardianApprove can require the guardian to sign the transaction
// itself rather than act through authz, a contract or interchain accounts.
// It records the transaction's messages too (types.WithTxMsgs), so that the
// approval, or a MsgSetAccountKeys, must be one of them.
// The signers are cached on the decoded tx, so this reads no state and charges
// no gas. If they cannot be read nothing is recorded, signature verification
// rejects the tx, and a guardian approval would fail closed anyway.
func recordTxSigners(ctx sdk.Context, tx sdk.Tx) sdk.Context {
	sigTx, ok := tx.(authsigning.SigVerifiableTx)
	if !ok {
		return ctx
	}
	signers, err := sigTx.GetSigners()
	if err != nil {
		return ctx
	}
	return types.WithTxMsgs(types.WithTxSigners(ctx, signers), tx.GetMsgs())
}

// checkClassicalPolicy rejects a transaction when any of its signers signs
// classically and the chain's classical policy for that signer's account class
// is not ALLOWED.
//
// While both classes are ALLOWED it does one gas-free store read and nothing
// else. Otherwise every signer from GetSigners is classified, so fee payers,
// authz grantees and multi-signer transactions are all covered:
//
//   - a smart account by the authenticator its credential selects (the first
//     credential byte), read from the account contract's state;
//   - any other account by the public key on the account, unless it signs with
//     its registered keys, which are post-quantum.
//
// Anything that cannot be classified is classical.
func (d BeforeTxDecorator) checkClassicalPolicy(ctx sdk.Context, tx sdk.Tx, simulate bool, registered map[string]cryptotypes.PubKey) error {
	policy := d.aak.ClassicalPolicyForAnte(ctx)
	if policy.AllAllowed() {
		return nil
	}

	sigTx, ok := tx.(authsigning.SigVerifiableTx)
	if !ok {
		return errors.Wrap(sdkerrors.ErrTxDecode, "tx is not a SigVerifiableTx")
	}
	signers, err := sigTx.GetSigners()
	if err != nil {
		return err
	}
	sigs, err := sigTx.GetSignaturesV2()
	if err != nil {
		return err
	}
	if len(sigs) != len(signers) {
		return sdkerrors.ErrUnauthorized.Wrapf("invalid number of signer; expected: %d, got %d", len(signers), len(sigs))
	}

	for i, signer := range signers {
		addr := sdk.AccAddress(signer)
		acc := d.ak.GetAccount(ctx, addr)

		var (
			mode  types.ClassicalMode
			class types.SignatureClass
		)
		if smart, isSmart := acc.(*types.AbstractAccount); isSmart {
			mode = policy.SmartAccounts
			if mode == types.CLASSICAL_MODE_ALLOWED {
				continue
			}
			data, isSingle := sigs[i].Data.(*txsigning.SingleSignatureData)
			switch {
			case !isSingle:
				class = types.SignatureClassical
			case len(data.Signature) == 0:
				if simulate {
					continue
				}
				class = types.SignatureClassical
			default:
				class = d.aak.ClassifyAuthenticator(ctx, smart.GetAddress(), data.Signature[0])
			}
		} else {
			mode = policy.BaseAccounts
			if mode == types.CLASSICAL_MODE_ALLOWED {
				continue
			}
			if _, ok := registered[string(signer)]; ok {
				continue
			}
			if acc == nil || acc.GetPubKey() == nil {
				if simulate {
					continue
				}
				class = types.SignatureClassical
			} else {
				class = types.ClassifyPubKey(acc.GetPubKey())
			}
		}

		// ENROLL_ONLY cannot be stored in this release; if it is met it is
		// treated as FROZEN.
		if class == types.SignatureClassical {
			return types.ErrClassicalSignatureRejected.Wrapf("signer %s", addr)
		}
	}

	return nil
}
