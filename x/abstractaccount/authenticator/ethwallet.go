package authenticator

import (
	"bytes"
	"encoding/hex"
	"strconv"
	"strings"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	secpecdsa "github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
	"golang.org/x/crypto/sha3"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// GasEthWallet is the native gas of verifying an EthWallet credential: one
// public key recovery and two keccak256 hashes (BenchmarkVerifyEthWallet).
const GasEthWallet uint64 = 1100

func init() {
	RegisterVerifier(types.AuthenticatorEthWallet, func(Deps) (Verifier, bool) { return ethWalletVerifier{}, true })
}

// ethWalletVerifier mirrors the contract's EthWallet authenticator. It
// recovers the signer's public key from the signature over the EIP-191
// personal-message hash of the sign bytes and accepts only when the
// recovered key's address equals the stored address. The credential carries
// only the signature; a public key never comes from it.
type ethWalletVerifier struct{}

func (ethWalletVerifier) Kind() types.AuthenticatorKind { return types.AuthenticatorEthWallet }

func (ethWalletVerifier) Gas(Authenticator, []byte) uint64 { return GasEthWallet }

func (ethWalletVerifier) Verify(in Input, a Authenticator, sig []byte) (Outcome, Reason) {
	address, ok := ethAddressBytes(a.Address, in.Profile.EthAddressStrict)
	if !ok {
		return OutcomeReject, ReasonEthAddress
	}
	if len(sig) != 65 {
		return OutcomeReject, ReasonSignatureLength
	}
	recoveryID, ok := ethRecoveryID(sig[64])
	if !ok {
		return OutcomeReject, ReasonBadSignature
	}

	// decred's compact form: header (27 + recovery id, uncompressed) || r || s.
	// A high s is accepted; recovery yields the same key the wasm VM
	// recovers after normalizing s and flipping the recovery id.
	compact := make([]byte, 65)
	compact[0] = 27 + recoveryID
	copy(compact[1:], sig[:64])
	pub, _, err := secpecdsa.RecoverCompact(compact, ethMessageHash(in.SignBytes))
	if err != nil {
		return OutcomeReject, ReasonEthRecovery
	}
	if !bytes.Equal(ethAddressOf(pub), address) {
		return OutcomeReject, ReasonEthRecovery
	}
	return OutcomeAccept, ReasonOK
}

// ethAddressBytes decodes a stored EthWallet address the way the deployed
// code does. Strict codes require a "0x" prefix and exactly 42 characters;
// the others drop the first two characters, whatever they are. Both decode
// hex of either case.
func ethAddressBytes(address string, strict bool) ([]byte, bool) {
	if strict && (!strings.HasPrefix(address, "0x") || len(address) != 42) {
		return nil, false
	}
	if len(address) < 2 {
		return nil, false
	}
	bz, err := hex.DecodeString(address[2:])
	if err != nil {
		return nil, false
	}
	return bz, true
}

// ethRecoveryID maps the signature's v byte to a recovery id: 0 and 27 are
// 0, 1 and 28 are 1; anything else is refused.
func ethRecoveryID(v byte) (byte, bool) {
	switch v {
	case 0, 27:
		return 0, true
	case 1, 28:
		return 1, true
	default:
		return 0, false
	}
}

// ethMessageHash is keccak256("\x19Ethereum Signed Message:\n" || decimal(len(msg)) || msg).
func ethMessageHash(msg []byte) []byte {
	h := sha3.NewLegacyKeccak256()
	h.Write([]byte("\x19Ethereum Signed Message:\n"))
	h.Write([]byte(strconv.Itoa(len(msg))))
	h.Write(msg)
	return h.Sum(nil)
}

// ethAddressOf is the last 20 bytes of keccak256 of the uncompressed public
// key without its 0x04 tag.
func ethAddressOf(pub *secp256k1.PublicKey) []byte {
	h := sha3.NewLegacyKeccak256()
	h.Write(pub.SerializeUncompressed()[1:])
	return h.Sum(nil)[12:]
}
