package abstractaccount

import (
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authante "github.com/cosmos/cosmos-sdk/x/auth/ante"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"

	"github.com/burnt-labs/xion/x/abstractaccount/keeper"
)

// SetPubKeyDecorator is the SDK's SetPubKeyDecorator, and also lets a signer
// attach its registered public key to the transaction.
//
// The SDK requires an attached key to derive the signer's address. A wallet
// that attaches the key it signs with, as the SDK's account rekeying
// (ADR-034) requires, could then not sign with a registered key.
type SetPubKeyDecorator struct {
	aak keeper.Keeper
	ak  authante.AccountKeeper
}

// NewSetPubKeyDecorator returns a SetPubKeyDecorator.
func NewSetPubKeyDecorator(aak keeper.Keeper, ak authante.AccountKeeper) SetPubKeyDecorator {
	return SetPubKeyDecorator{aak: aak, ak: ak}
}

func (d SetPubKeyDecorator) AnteHandle(ctx sdk.Context, tx sdk.Tx, simulate bool, next sdk.AnteHandler) (sdk.Context, error) {
	stock := authante.NewSetPubKeyDecorator(d.ak)
	sigTx, ok := tx.(authsigning.Tx)
	if !ok {
		return stock.AnteHandle(ctx, tx, simulate, next)
	}
	view, changed := withoutRegisteredKeys(sigTx, accountKeySigners(ctx, tx, d.aak))
	if !changed {
		return stock.AnteHandle(ctx, tx, simulate, next)
	}
	return stock.AnteHandle(ctx, view, simulate, func(ctx sdk.Context, _ sdk.Tx, simulate bool) (sdk.Context, error) {
		return next(ctx, tx, simulate)
	})
}

// registeredKeysOmitted is a transaction whose signers left out their
// registered public keys. Leaving a key out is always allowed for an account
// that has its own, and only such an account can register keys.
type registeredKeysOmitted struct {
	authsigning.Tx
	pubKeys []cryptotypes.PubKey
}

func (t registeredKeysOmitted) GetPubKeys() ([]cryptotypes.PubKey, error) { return t.pubKeys, nil }

// withoutRegisteredKeys returns tx without the attached keys that are the
// signer's registered key, and whether there were any.
func withoutRegisteredKeys(tx authsigning.Tx, registered map[string]cryptotypes.PubKey) (authsigning.Tx, bool) {
	if len(registered) == 0 {
		return tx, false
	}
	signers, err := tx.GetSigners()
	if err != nil {
		return tx, false
	}
	attached, err := tx.GetPubKeys()
	if err != nil || len(attached) != len(signers) {
		return tx, false
	}
	pubKeys, changed := make([]cryptotypes.PubKey, len(attached)), false
	for i, pubKey := range attached {
		if key, ok := registered[string(signers[i])]; ok && pubKey != nil && pubKey.Equals(key) {
			changed = true
			continue
		}
		pubKeys[i] = pubKey
	}
	return registeredKeysOmitted{Tx: tx, pubKeys: pubKeys}, changed
}
