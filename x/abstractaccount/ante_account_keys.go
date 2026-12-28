package abstractaccount

import (
	"context"
	"math"

	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	multisigtypes "github.com/cosmos/cosmos-sdk/crypto/types/multisig"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	txsigning "github.com/cosmos/cosmos-sdk/types/tx/signing"
	authante "github.com/cosmos/cosmos-sdk/x/auth/ante"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	"github.com/burnt-labs/xion/x/abstractaccount/keeper"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// A regular account can register post-quantum keys (MsgSetAccountKeys) and sign
// with them at the same address. Its own public key stays on the account and
// keeps working, so each signature is checked against one or the other: the
// registered keys when the account has them and the signature has their form
// (types.AccountKeys.Matches), and the account's own key otherwise.
//
// The checks themselves are the SDK's. Its decorators read an account's public
// key through the account keeper, so accountKeysView hands them the account
// with the registered key in its place. Sequence, unordered nonce, multisig and
// recheck handling stay in one implementation.

// accountKeySigners returns the registered public key for every signer whose
// signature has the form of its registered keys, by address. It reads state
// only for signers whose signature has an ML-DSA size, and charges no gas.
// Malformed transactions give nothing here: the SDK's decorators reject them.
func accountKeySigners(ctx sdk.Context, tx sdk.Tx, aak keeper.Keeper) map[string]cryptotypes.PubKey {
	sigTx, ok := tx.(authsigning.SigVerifiableTx)
	if !ok {
		return nil
	}
	sigs, err := sigTx.GetSignaturesV2()
	if err != nil {
		return nil
	}
	signers, err := sigTx.GetSigners()
	if err != nil || len(signers) != len(sigs) {
		return nil
	}

	var registered map[string]cryptotypes.PubKey
	for i, sig := range sigs {
		if !types.MayBeAccountKeySignature(sig.Data) {
			continue
		}
		keys, found := aak.AccountKeysForAnte(ctx, signers[i])
		if !found || !keys.Matches(sig.Data) {
			continue
		}
		pubKey := keys.PubKey()
		if signsWithOwnMLDSAKey(sig.PubKey, pubKey) {
			continue
		}
		if registered == nil {
			registered = make(map[string]cryptotypes.PubKey, len(sigs))
		}
		registered[string(signers[i])] = pubKey
	}
	return registered
}

// signsWithOwnMLDSAKey reports whether the public key attached to a signature
// says that the account's own key made it, although it has the form of the
// registered keys. Two ML-DSA keys can only be told apart by the attached key.
//
// An account that holds an ML-DSA key cannot register others, so no account has
// both today. It could once the SDK lets an account replace its own key
// (ADR-034).
func signsWithOwnMLDSAKey(attached, registered cryptotypes.PubKey) bool {
	return attached != nil && !attached.Equals(registered) && types.HoldsMLDSAKey(attached)
}

// mustVerifyOnRecheck reports whether a signature may be by registered keys of
// an account that has some. The SDK skips signature checks when CometBFT
// rechecks its mempool, because an account's own key never changes. Registered
// keys do: a transaction signed with replaced keys would otherwise stay in the
// mempool, be proposed, and fail without paying a fee.
func mustVerifyOnRecheck(ctx sdk.Context, tx sdk.Tx, aak keeper.Keeper) bool {
	sigTx, ok := tx.(authsigning.SigVerifiableTx)
	if !ok {
		return false
	}
	sigs, err := sigTx.GetSignaturesV2()
	if err != nil {
		return false
	}
	signers, err := sigTx.GetSigners()
	if err != nil || len(signers) != len(sigs) {
		return false
	}
	for i, sig := range sigs {
		if !types.MayBeAccountKeySignature(sig.Data) {
			continue
		}
		if _, found := aak.AccountKeysForAnte(ctx, signers[i]); found {
			return true
		}
	}
	return false
}

// verifySignatures runs the SDK's SigVerificationDecorator, which sees
// registered keys for the signers that use them.
func (d BeforeTxDecorator) verifySignatures(
	ctx sdk.Context, tx sdk.Tx, simulate bool, next sdk.AnteHandler, registered map[string]cryptotypes.PubKey,
) (sdk.Context, error) {
	svd := authante.NewSigVerificationDecorator(withAccountKeys(d.ak, registered), d.signModeHandler)
	if !ctx.IsReCheckTx() || !mustVerifyOnRecheck(ctx, tx, d.aak) {
		return svd.AnteHandle(ctx, tx, simulate, next)
	}
	return svd.AnteHandle(ctx.WithIsReCheckTx(false), tx, simulate, func(ctx sdk.Context, tx sdk.Tx, simulate bool) (sdk.Context, error) {
		return next(ctx.WithIsReCheckTx(true), tx, simulate)
	})
}

// recordAccountKeySigners records in ctx which signers sign with their
// registered keys (types.WithAccountKeySigners), for MsgSetAccountKeys.
func recordAccountKeySigners(ctx sdk.Context, registered map[string]cryptotypes.PubKey) sdk.Context {
	if len(registered) == 0 {
		return ctx
	}
	signers := make(map[string]struct{}, len(registered))
	for addr := range registered {
		signers[addr] = struct{}{}
	}
	return types.WithAccountKeySigners(ctx, signers)
}

// accountKeysView is an account keeper that returns the signers in registered
// with their registered public key. Decorators given this view must not store
// the accounts they read from it.
type accountKeysView struct {
	authante.AccountKeeper
	registered map[string]cryptotypes.PubKey
}

// withAccountKeys returns ak itself when no signer uses registered keys.
func withAccountKeys(ak authante.AccountKeeper, registered map[string]cryptotypes.PubKey) authante.AccountKeeper {
	if len(registered) == 0 {
		return ak
	}
	return accountKeysView{AccountKeeper: ak, registered: registered}
}

func (v accountKeysView) GetAccount(ctx context.Context, addr sdk.AccAddress) sdk.AccountI {
	acc := v.AccountKeeper.GetAccount(ctx, addr)
	pubKey, ok := v.registered[string(addr)]
	if acc == nil || !ok {
		return acc
	}
	return registeredKeyAccount{AccountI: acc, pubKey: pubKey}
}

// SetAccount panics: storing an account read from the view is a bug.
func (v accountKeysView) SetAccount(context.Context, sdk.AccountI) {
	panic("abstractaccount: the registered keys view is read-only")
}

type registeredKeyAccount struct {
	sdk.AccountI
	pubKey cryptotypes.PubKey
}

func (a registeredKeyAccount) GetPubKey() cryptotypes.PubKey { return a.pubKey }

// SigGasConsumeDecorator is the SDK's SigGasConsumeDecorator, charging a signer
// that uses registered keys for those keys.
type SigGasConsumeDecorator struct {
	aak      keeper.Keeper
	ak       authante.AccountKeeper
	consumer authante.SignatureVerificationGasConsumer
}

// NewSigGasConsumeDecorator returns a SigGasConsumeDecorator. A nil consumer
// means SigVerificationGasConsumer.
func NewSigGasConsumeDecorator(aak keeper.Keeper, ak authante.AccountKeeper, consumer authante.SignatureVerificationGasConsumer) SigGasConsumeDecorator {
	if consumer == nil {
		consumer = SigVerificationGasConsumer
	}
	return SigGasConsumeDecorator{aak: aak, ak: ak, consumer: consumer}
}

func (d SigGasConsumeDecorator) AnteHandle(ctx sdk.Context, tx sdk.Tx, simulate bool, next sdk.AnteHandler) (sdk.Context, error) {
	ak := withAccountKeys(d.ak, accountKeySigners(ctx, tx, d.aak))
	return authante.NewSigGasConsumeDecorator(ak, d.consumer).AnteHandle(ctx, tx, simulate, next)
}

// mlDsa87VerifyCost is the gas for one ML-DSA-87 verification: 8/5 of x/auth's
// ML-DSA-65 price, so governance moves both together. BenchmarkMLDSA in
// internal/pqverify reproduces the ratio.
func mlDsa87VerifyCost(params authtypes.Params) uint64 {
	base := params.SigVerifyCostMlDsa65
	extra := base / 5 * 3
	if base > math.MaxUint64-extra {
		return math.MaxUint64
	}
	return base + extra
}

// holdsMlDsa87 reports whether a registered threshold key has an ML-DSA-87
// member. Account public keys never do.
func holdsMlDsa87(pk multisigtypes.PubKey) bool {
	for _, member := range pk.GetPubKeys() {
		if _, ok := member.(*types.MlDsa87PubKey); ok {
			return true
		}
	}
	return false
}

// consumeThresholdGas charges for each signature of a registered threshold key.
// The SDK's own multisig pricing does not know ML-DSA-87. Only signatures that
// passed types.AccountKeys.Matches get here, so the bit array and signatures
// line up with the keys.
func consumeThresholdGas(meter storetypes.GasMeter, sig txsigning.SignatureV2, pk multisigtypes.PubKey, params authtypes.Params) error {
	data, ok := sig.Data.(*txsigning.MultiSignatureData)
	if !ok {
		return types.ErrInvalidAccountKeys.Wrapf("expected a multisig signature, got %T", sig.Data)
	}
	for i, member := range pk.GetPubKeys() {
		if !data.BitArray.GetIndex(i) {
			continue
		}
		if err := SigVerificationGasConsumer(meter, txsigning.SignatureV2{PubKey: member, Sequence: sig.Sequence}, params); err != nil {
			return err
		}
	}
	return nil
}
