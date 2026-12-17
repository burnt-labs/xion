package types

import (
	"bytes"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"math/big"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/iden3/go-iden3-crypto/poseidon"

	"cosmossdk.io/errors"

	sdkError "github.com/cosmos/cosmos-sdk/types/errors"

	"github.com/burnt-labs/xion/internal/gaspanic"
)

// PubkeyHasher emulates the PubkeyHasher logic from Circom
func PreparePubkeyForHashing(pubkey []*big.Int, n, k int) []*big.Int {
	// Step 1: Calculate k2_chunked_size
	k2ChunkedSize := k >> 1
	if k%2 == 1 {
		k2ChunkedSize++
	}

	// Step 2: Prepare pubkey_hash_input with correct size
	pubkeyHashInput := make([]*big.Int, k2ChunkedSize)

	// Step 3: Populate pubkey_hash_input based on conditions
	for i := 0; i < k2ChunkedSize; i++ {
		if i == k2ChunkedSize-1 && k2ChunkedSize%2 == 1 {
			// Last element, odd case: only one element at this index
			pubkeyHashInput[i] = pubkey[2*i]
		} else {
			// Combine two elements from pubkey with shift
			term1 := new(big.Int).Set(pubkey[2*i])
			term2 := new(big.Int).Lsh(pubkey[2*i+1], uint(n)) //nolint:gosec // disable G115
			pubkeyHashInput[i] = new(big.Int).Add(term1, term2)
		}
	}

	return pubkeyHashInput
}

const (
	CircomBigintN = 121
	CircomBigintK = 17
)

func BigIntToChunkedBytes(num *big.Int, bytesPerChunk, numChunks int) []*big.Int {
	res := make([]*big.Int, 0, numChunks)

	// Define the mask as (1 << (8 * bytesPerChunk)) - 1
	msk := new(big.Int).Lsh(big.NewInt(1), uint(bytesPerChunk)) //nolint:gosec // disable G115
	msk.Sub(msk, big.NewInt(1))

	for i := 0; i < numChunks; i++ {
		// Shift the number to the right by i * bytesPerChunk * 8 bits
		shifted := new(big.Int).Rsh(num, uint(i*bytesPerChunk)) //nolint:gosec // disable G115
		// Mask to get the chunk and convert to string
		chunk := new(big.Int).And(shifted, msk)
		res = append(res, chunk)
	}

	return res
}

func ConvertStringArrayToBigInt(arr []string) ([]*big.Int, error) {
	res := make([]*big.Int, len(arr))

	for i := 0; i < len(arr); i++ {
		val, isSet := new(big.Int).SetString(arr[i], 10)
		if !isSet {
			return nil, errors.Wrap(sdkError.ErrInvalidRequest, "failed to set big.Int")
		}
		res[i] = val
	}
	return res, nil
}

// This is an helper method for objects encoded as an array of 31byte (bn254) string objects  little-endian bytes
func ConvertBigIntArrayToString(arr []*big.Int) (string, error) {
	var allBytes []byte

	for fieldIndex := range arr {
		field := arr[fieldIndex]

		fieldElem := fr.NewElement(0)
		fieldBytes := fieldElem.SetBigInt(field).Bytes()
		allBytes = append(allBytes, ToLittleEndianWithLeadingZerosTrimming(fieldBytes[:])...)
	}
	// Trim trailing null bytes that may result from field element padding
	return string(bytes.TrimRight(allBytes, "\x00")), nil
}

// ToLittleEndianWithLeadingZerosTrimming converts a big-endian byte slice to
// little-endian and removes trailing zero bytes (which were leading zeros in the
// original big-endian representation).
//
// The input b is assumed to be big-endian (e.g. the 32-byte canonical encoding
// of a BN254 field element). We reverse first to obtain the little-endian form,
// then trim any trailing zero bytes that carry no significance.
//
// A BN254 field element whose value is exactly zero must not produce an empty
// slice, because that would be indistinguishable from the absence of data and
// would cause two distinct inputs to hash to the same Poseidon value.  For
// the zero element, a single 0x00 byte is returned instead.
func ToLittleEndianWithLeadingZerosTrimming(b []byte) []byte {
	// Reverse into a new buffer to produce little-endian bytes.
	n := len(b)
	result := make([]byte, n)
	for i := 0; i < n; i++ {
		result[i] = b[n-1-i]
	}

	// Trim trailing zero bytes (these were leading zeros in the big-endian input
	// and carry no value in the little-endian representation).
	end := n
	for end > 0 && result[end-1] == 0 {
		end--
	}

	// If every byte was zero the input represents the zero field element.
	// Return a single zero byte so callers can distinguish it from "no data".
	if end == 0 {
		return []byte{0x00}
	}

	return result[:end]
}

// Converts a base64 encoded string `pk` into a PEM format key. It essentially adds the PEM header and footer
func FormatToPemKey(pk string, isPrivateKey bool) string {
	// Determine the necessary padding for base64 encoding
	pad := (4 - (len(pk) % 4)) % 4
	pkPadded := pk + string(bytes.Repeat([]byte("="), pad))

	// Insert newline every 64 characters
	var formattedPk bytes.Buffer
	for i := 0; i < len(pkPadded); i += 64 {
		end := i + 64
		if end > len(pkPadded) {
			end = len(pkPadded)
		}
		formattedPk.WriteString(pkPadded[i:end] + "\n")
	}

	// Wrap in PEM format
	var pemKey string
	if isPrivateKey {
		pemKey = fmt.Sprintf("-----BEGIN PRIVATE KEY-----\n%s-----END PRIVATE KEY-----\n", formattedPk.String())
	} else {
		pemKey = fmt.Sprintf("-----BEGIN PUBLIC KEY-----\n%s-----END PUBLIC KEY-----\n", formattedPk.String())
	}
	return pemKey
}

// compute the poseidon hash of a pem encoded public key without the PEM header and footer
func ComputePoseidonHash(pub string) (*big.Int, error) {
	// make sure the public key is base64 encoded
	if _, err := base64.StdEncoding.DecodeString(pub); err != nil {
		return nil, errors.Wrap(sdkError.ErrInvalidRequest, err.Error())
	}
	// write pubkey to PEM
	var publicKey *rsa.PublicKey
	pemKey := FormatToPemKey(pub, false)
	block, _ := pem.Decode([]byte(pemKey))
	if block == nil {
		return nil, errors.Wrap(sdkError.ErrInvalidRequest, "public key is invalid")
	}
	if key, err := x509.ParsePKCS1PublicKey(block.Bytes); err != nil {
		if key, err := x509.ParsePKIXPublicKey(block.Bytes); err != nil {
			return nil, errors.Wrap(ErrParsingPubKey, "failed to decode public key")
		} else {
			rsaKey, ok := key.(*rsa.PublicKey)
			if !ok {
				return nil, errors.Wrap(ErrParsingPubKey, "key is not an RSA public key")
			}
			publicKey = rsaKey
		}
	} else {
		publicKey = key
	}
	modulus := publicKey.N
	// convert modulus to circom bigint bytes
	modulusBytes := BigIntToChunkedBytes(modulus, CircomBigintN, CircomBigintK)
	// prepare the pubkey for hashing
	pubKeyInputBigInt := PreparePubkeyForHashing(modulusBytes, CircomBigintN, CircomBigintK)
	// Wrap poseidon.Hash with panic recovery — the go-iden3-crypto poseidon
	// implementation can panic on zero-denominator inputs in the permutation.
	var (
		hash    *big.Int
		hashErr error
	)
	func() {
		defer func() {
			if r := recover(); r != nil {
				gaspanic.Rethrow(r)
				// Do not expose the recovered panic value in the returned error
				// to avoid leaking internal details or unbounded error sizes.
				_ = r
				hashErr = errors.Wrap(sdkError.ErrInvalidRequest, "panic during poseidon hash")
			}
		}()
		hash, hashErr = poseidon.Hash(pubKeyInputBigInt)
	}()
	if hashErr != nil {
		// hashErr may already be an SDK error (e.g. from the panic recovery
		// above), so return it directly to avoid double-wrapping, which would
		// both duplicate error prefixes and break errors.Is checks.
		return nil, hashErr
	}
	return hash, nil
}
