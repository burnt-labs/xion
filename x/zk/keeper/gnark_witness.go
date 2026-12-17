package keeper

import (
	"encoding/binary"
	"fmt"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/consensys/gnark/backend/groth16"
	groth16bn254 "github.com/consensys/gnark/backend/groth16/bn254"
)

// gnarkWitnessHeaderSize is the size of the header gnark writes in front of a
// serialized witness: number of public variables, number of secret variables
// and the vector length, each a big-endian uint32.
const gnarkWitnessHeaderSize = 12

// gnarkPublicWitnessLen returns the number of public witness elements the
// verifying key expects, matching the length check in groth16.Verify. G1.K
// holds one point for the constant one wire, one per public input and one
// per commitment.
func gnarkPublicWitnessLen(vk groth16.VerifyingKey) (int, error) {
	bnVk, ok := vk.(*groth16bn254.VerifyingKey)
	if !ok {
		return 0, fmt.Errorf("unsupported verifying key type %T", vk)
	}
	n := len(bnVk.G1.K) - len(bnVk.PublicAndCommitmentCommitted) - 1
	if n < 0 {
		return 0, fmt.Errorf("verifying key has no public input points")
	}
	return n, nil
}

// checkGnarkPublicWitness validates the header of a serialized public witness
// before it is decoded. gnark sizes its element buffer from the declared
// vector length, so the declared counts must match both the verifying key and
// the bytes actually present.
func checkGnarkPublicWitness(data []byte, expected int) error {
	if len(data) < gnarkWitnessHeaderSize {
		return fmt.Errorf("public witness is %d bytes, shorter than the %d byte header", len(data), gnarkWitnessHeaderSize)
	}
	nbPublic := uint64(binary.BigEndian.Uint32(data[0:4]))
	vectorLen := uint64(binary.BigEndian.Uint32(data[8:12]))

	if nbPublic != uint64(expected) {
		return fmt.Errorf("public witness declares %d public inputs, verifying key expects %d", nbPublic, expected)
	}
	if vectorLen != nbPublic {
		return fmt.Errorf("public witness declares %d elements for %d public inputs", vectorLen, nbPublic)
	}
	payload := uint64(len(data) - gnarkWitnessHeaderSize)
	if payload != vectorLen*fr.Bytes {
		return fmt.Errorf("public witness has %d payload bytes, header declares %d elements of %d bytes", payload, vectorLen, fr.Bytes)
	}
	return nil
}
