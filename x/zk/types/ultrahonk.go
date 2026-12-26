package types

import (
	"bytes"
	"encoding/binary"

	"github.com/consensys/gnark-crypto/ecc/bn254"
	"github.com/consensys/gnark-crypto/ecc/bn254/fp"

	errorsmod "cosmossdk.io/errors"
)

// The UltraHonk ZK format used by the pinned verifier has three header fields
// followed by 28 affine BN254 commitments, each encoded as four field elements.
const (
	honkHeaderBytes   = 3 * fp.Bytes
	honkPointBytes    = 4 * fp.Bytes
	honkVKeyBytes     = honkHeaderBytes + 28*honkPointBytes
	honkMaxLogSize    = 25
	honkPairingInputs = 8
)

// ValidateUltraHonkVKey checks the wire format entirely in Go. Key admission
// must give the same result regardless of the native verifier linked at build time.
func ValidateUltraHonkVKey(data []byte) error {
	if len(data) != honkVKeyBytes {
		return errorsmod.Wrapf(ErrInvalidVKey, "ultrahonk vkey: expected %d bytes, got %d", honkVKeyBytes, len(data))
	}

	var header [3]uint64
	for i := range header {
		word := data[i*fp.Bytes : (i+1)*fp.Bytes]
		if !bytes.Equal(word[:fp.Bytes-8], make([]byte, fp.Bytes-8)) {
			return errorsmod.Wrapf(ErrInvalidVKey, "ultrahonk vkey: header field %d exceeds uint64", i)
		}
		header[i] = binary.BigEndian.Uint64(word[fp.Bytes-8:])
	}
	logSize, inputs, offset := header[0], header[1], header[2]
	if logSize == 0 || logSize > honkMaxLogSize {
		return errorsmod.Wrap(ErrInvalidVKey, "ultrahonk vkey: invalid circuit size")
	}
	// The key counts the pairing accumulator in addition to user inputs.
	if inputs < honkPairingInputs || inputs-honkPairingInputs > MaxAllowedProofOrInputSizeBytes/fp.Bytes {
		return errorsmod.Wrap(ErrInvalidVKey, "ultrahonk vkey: invalid public input count")
	}
	size := uint64(1) << logSize
	if offset > size || inputs > size-offset {
		return errorsmod.Wrap(ErrInvalidVKey, "ultrahonk vkey: public inputs exceed circuit size")
	}

	// IsOnCurve also accepts the canonical (0, 0) encoding of infinity.
	for pos := honkHeaderBytes; pos < len(data); pos += honkPointBytes {
		point := data[pos : pos+honkPointBytes]
		var p bn254.G1Affine
		if !decodeHonkCoordinate(&p.X, point[:2*fp.Bytes]) ||
			!decodeHonkCoordinate(&p.Y, point[2*fp.Bytes:]) || !p.IsOnCurve() {
			return errorsmod.Wrapf(ErrInvalidVKey, "ultrahonk vkey: invalid commitment %d", (pos-honkHeaderBytes)/honkPointBytes)
		}
	}
	return nil
}

// UltraHonkPublicInputs returns how many public inputs a request for the key
// has. The key must have passed ValidateUltraHonkVKey. Its own count includes
// the pairing points, which a request does not list.
func UltraHonkPublicInputs(vkey []byte) uint64 {
	return binary.BigEndian.Uint64(vkey[2*fp.Bytes-8:2*fp.Bytes]) - honkPairingInputs
}

// Coordinates are split into low (136 bits) and high (118 bits) limbs, each
// big-endian. Check the padding before joining them. SetBytesCanonical enforces
// both the remaining high bits and the base-field modulus without reducing.
func decodeHonkCoordinate(dst *fp.Element, limbs []byte) bool {
	const lowBytes = 136 / 8
	const highBytes = fp.Bytes - lowBytes
	lo, hi := limbs[:fp.Bytes], limbs[fp.Bytes:]
	var encoded [fp.Bytes]byte
	if !bytes.Equal(lo[:highBytes], encoded[:highBytes]) || !bytes.Equal(hi[:lowBytes], encoded[:lowBytes]) {
		return false
	}
	copy(encoded[:highBytes], hi[lowBytes:])
	copy(encoded[highBytes:], lo[highBytes:])
	return dst.SetBytesCanonical(encoded[:]) == nil
}
