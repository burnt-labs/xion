package types

import (
	"bytes"
	"encoding/binary"
	"fmt"

	"github.com/cometbft/cometbft/crypto/tmhash"

	"github.com/cosmos/cosmos-sdk/crypto/keys/mldsa65"
	"github.com/cosmos/cosmos-sdk/crypto/keys/multisig"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	multisigtypes "github.com/cosmos/cosmos-sdk/crypto/types/multisig"
	sdk "github.com/cosmos/cosmos-sdk/types"
	txsigning "github.com/cosmos/cosmos-sdk/types/tx/signing"

	"github.com/burnt-labs/xion/internal/pqverify"
)

// MaxAccountKeys is the most keys an account can register. It equals x/auth's
// default tx_sig_limit, which bounds the members of a multisig account.
const MaxAccountKeys = 7

// AccountKeyProofGas is the gas for checking one key's proof. It is x/auth's
// price of a secp256k1 verification, which takes longer than ML-DSA-65 and
// ML-DSA-87 do.
const AccountKeyProofGas uint64 = 1_000

// accountKeysProofDomain starts the proof bytes. No transaction's sign bytes
// start with it, so a proof cannot be used as a transaction signature.
const accountKeysProofDomain = "abstractaccount.v1.MsgSetAccountKeys"

// AccountKeysProofBytes returns the bytes that every key signs to be registered
// (pure mode, empty context): the domain string, then the chain ID, the address,
// the threshold, and each key's scheme and bytes. Strings and keys are preceded
// by their length, and every number is a big-endian uint32.
func AccountKeysProofBytes(chainID string, keys AccountKeys) []byte {
	number := func(out []byte, n uint32) []byte { return binary.BigEndian.AppendUint32(out, n) }
	field := func(out, value []byte) []byte { return append(number(out, uint32(len(value))), value...) }

	out := []byte(accountKeysProofDomain)
	out = field(out, []byte(chainID))
	out = field(out, []byte(keys.Address))
	out = number(out, keys.Threshold)
	for _, key := range keys.Keys {
		out = number(out, uint32(key.Scheme))
		out = field(out, key.Key)
	}
	return out
}

// sizes returns the public key and signature sizes of the scheme, and false
// for a scheme that cannot be registered.
func (s KeyScheme) sizes() (key, signature int, ok bool) {
	switch s {
	case KEY_SCHEME_ML_DSA_65:
		return pqverify.MLDSA65PublicKeySize, pqverify.MLDSA65SignatureSize, true
	case KEY_SCHEME_ML_DSA_87:
		return pqverify.MLDSA87PublicKeySize, pqverify.MLDSA87SignatureSize, true
	default:
		return 0, 0, false
	}
}

// Validate checks that the scheme is supported and the key has exactly its
// size.
func (k AccountKey) Validate() error {
	size, _, ok := k.Scheme.sizes()
	if !ok {
		return ErrInvalidAccountKeys.Wrapf("unsupported key scheme %d", int32(k.Scheme))
	}
	if len(k.Key) != size {
		return ErrInvalidAccountKeys.Wrapf("a %s key is %d bytes, got %d", k.Scheme, size, len(k.Key))
	}
	return nil
}

// pubKey returns the key as an SDK public key.
func (k AccountKey) pubKey() cryptotypes.PubKey {
	if k.Scheme == KEY_SCHEME_ML_DSA_87 {
		return &MlDsa87PubKey{Key: k.Key}
	}
	return &mldsa65.PubKey{Key: k.Key}
}

// Validate checks the address, the threshold and every key. The same key
// cannot appear twice: one signer would count twice toward the threshold.
func (a AccountKeys) Validate() error {
	addr, err := sdk.AccAddressFromBech32(a.Address)
	if err != nil {
		return ErrInvalidAccountKeys.Wrapf("address: %s", err)
	}
	if addr.String() != a.Address {
		return ErrInvalidAccountKeys.Wrap("address is not in canonical form")
	}
	if len(a.Keys) == 0 || len(a.Keys) > MaxAccountKeys {
		return ErrInvalidAccountKeys.Wrapf("between 1 and %d keys, got %d", MaxAccountKeys, len(a.Keys))
	}
	if a.Threshold == 0 || uint64(a.Threshold) > uint64(len(a.Keys)) {
		return ErrInvalidAccountKeys.Wrapf("threshold must be between 1 and %d, got %d", len(a.Keys), a.Threshold)
	}
	for i, key := range a.Keys {
		if err := key.Validate(); err != nil {
			return fmt.Errorf("key %d: %w", i, err)
		}
		for j := range i {
			if bytes.Equal(a.Keys[j].Key, key.Key) {
				return ErrInvalidAccountKeys.Wrapf("keys %d and %d are the same", j, i)
			}
		}
	}
	return nil
}

// PubKey returns the public key that verifies the account's signatures: the
// key itself for a single key, or a threshold key over all of them. The record
// must be valid.
func (a AccountKeys) PubKey() cryptotypes.PubKey {
	if len(a.Keys) == 1 {
		return a.Keys[0].pubKey()
	}
	members := make([]cryptotypes.PubKey, len(a.Keys))
	for i, key := range a.Keys {
		members[i] = key.pubKey()
	}
	return multisig.NewLegacyAminoPubKey(int(a.Threshold), members)
}

// Matches reports whether data has the form of a signature by these keys: a
// supported sign mode and exactly the signature size of each signing key's
// scheme. It decides which key a signature is checked against, and verifies
// nothing. ML-DSA signatures are thousands of bytes, so no signature by a
// classical key has this form.
func (a AccountKeys) Matches(data txsigning.SignatureData) bool {
	if len(a.Keys) == 1 {
		return a.Keys[0].matches(data)
	}
	multi, ok := data.(*txsigning.MultiSignatureData)
	if !ok || multi.BitArray == nil || multi.BitArray.Count() != len(a.Keys) {
		return false
	}
	next := 0
	for i, key := range a.Keys {
		if !multi.BitArray.GetIndex(i) {
			continue
		}
		if next >= len(multi.Signatures) || !key.matches(multi.Signatures[next]) {
			return false
		}
		next++
	}
	return next > 0 && next == len(multi.Signatures)
}

func (k AccountKey) matches(data txsigning.SignatureData) bool {
	single, ok := data.(*txsigning.SingleSignatureData)
	if !ok {
		return false
	}
	switch single.SignMode {
	case txsigning.SignMode_SIGN_MODE_DIRECT, txsigning.SignMode_SIGN_MODE_LEGACY_AMINO_JSON:
	default:
		return false
	}
	_, size, ok := k.Scheme.sizes()
	return ok && len(single.Signature) == size
}

// MayBeAccountKeySignature reports whether data contains a signature of an
// ML-DSA size. It is a cheap filter: when it is false, no registered key can
// have made the signature and the account's keys need not be read.
func MayBeAccountKeySignature(data txsigning.SignatureData) bool {
	switch data := data.(type) {
	case *txsigning.SingleSignatureData:
		n := len(data.Signature)
		return n == pqverify.MLDSA65SignatureSize || n == pqverify.MLDSA87SignatureSize
	case *txsigning.MultiSignatureData:
		for _, member := range data.Signatures {
			if single, ok := member.(*txsigning.SingleSignatureData); ok && MayBeAccountKeySignature(single) {
				return true
			}
		}
	}
	return false
}

// HoldsMLDSAKey reports whether pk is an ML-DSA-65 account key, or a multisig
// with one among its members.
func HoldsMLDSAKey(pk cryptotypes.PubKey) bool {
	return holdsMLDSAKey(pk, 0)
}

func holdsMLDSAKey(pk cryptotypes.PubKey, depth int) bool {
	switch key := pk.(type) {
	case *mldsa65.PubKey:
		return true
	case multisigtypes.PubKey:
		if depth >= maxMultisigDepth {
			return true
		}
		for _, member := range key.GetPubKeys() {
			if holdsMLDSAKey(member, depth+1) {
				return true
			}
		}
	}
	return false
}

// ------------------------------- MlDsa87PubKey -------------------------------

const mlDsa87KeyType = "ml_dsa_87"

var _ cryptotypes.PubKey = &MlDsa87PubKey{}

// Address follows the SDK's ML-DSA-65 keys: SHA-256 truncated to 20 bytes. No
// account is derived from it.
func (m *MlDsa87PubKey) Address() cryptotypes.Address {
	return cryptotypes.Address(tmhash.SumTruncated(m.Key))
}

// Bytes returns the encoded public key.
func (m *MlDsa87PubKey) Bytes() []byte { return m.Key }

// VerifySignature verifies a pure-mode ML-DSA-87 signature with an empty
// context, as the chain's ML-DSA-65 keys do.
func (m *MlDsa87PubKey) VerifySignature(msg, sig []byte) bool {
	return pqverify.VerifyMLDSA87(m.Key, msg, sig, nil)
}

// Equals reports whether other is the same ML-DSA-87 key.
func (m *MlDsa87PubKey) Equals(other cryptotypes.PubKey) bool {
	return other != nil && m.Type() == other.Type() && bytes.Equal(m.Bytes(), other.Bytes())
}

// Type returns the key type name.
func (m *MlDsa87PubKey) Type() string { return mlDsa87KeyType }

// String returns the key in hex.
func (m *MlDsa87PubKey) String() string { return fmt.Sprintf("PubKeyMlDsa87{%X}", m.Key) }
