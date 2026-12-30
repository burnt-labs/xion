package types_test

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"testing"

	"github.com/consensys/gnark-crypto/ecc/bn254/fp"
	"github.com/stretchr/testify/require"

	"github.com/burnt-labs/xion/x/zk/types"
)

func TestUltraHonkVKeyAdmission(t *testing.T) {
	key, err := os.ReadFile("../keeper/testdata/barretenberg/vk")
	require.NoError(t, err)
	require.Len(t, key, 3680)
	const system = types.ProofSystemUltraHonk
	require.NoError(t, types.ValidateVKeyForProofSystem(key, uint64(len(key)), system))
	require.ErrorIs(t, types.ValidateVKeyForProofSystem(key, uint64(len(key)-1), system), types.ErrVKeyTooLarge)

	authority := getValidAuthority()
	for _, tc := range []struct {
		name string
		data []byte
		ok   bool
	}{
		{"reference", key, true},
		{"missing byte", key[:len(key)-1], false},
		{"trailing byte", append(bytes.Clone(key), 0), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			add := types.MsgAddVKey{Authority: authority, Name: "test", VkeyBytes: tc.data, ProofSystem: system}
			update := types.MsgUpdateVKey{Authority: authority, Name: "test", VkeyBytes: tc.data, ProofSystem: system}
			gs := types.NewGenesisState([]types.VKeyWithID{{
				Id: 1, Vkey: types.VKey{Name: "test", ProofSystem: system, KeyBytes: tc.data},
			}}, types.DefaultParams())
			for _, err := range []error{add.ValidateBasic(), update.ValidateBasic(), gs.Validate()} {
				if tc.ok {
					require.NoError(t, err)
				} else {
					require.ErrorIs(t, err, types.ErrInvalidVKey)
				}
			}
		})
	}
}

func TestUltraHonkVKeyHeader(t *testing.T) {
	key, err := os.ReadFile("../keeper/testdata/barretenberg/vk")
	require.NoError(t, err)
	for _, tc := range []struct {
		name                    string
		logSize, inputs, offset uint64
		ok                      bool
	}{
		{"exact fit", 3, 8, 0, true},
		{"last row", 5, 9, 23, true},
		{"maximums", 25, 16392, 0, true},
		{"empty circuit", 0, 8, 0, false},
		{"circuit too large", 26, 8, 0, false},
		{"too few inputs", 5, 7, 0, false},
		{"too many inputs", 25, 16393, 0, false},
		{"past last row", 5, 9, 24, false},
		{"offset overflow", 5, 9, math.MaxUint64, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := bytes.Clone(key)
			for i, v := range []uint64{tc.logSize, tc.inputs, tc.offset} {
				binary.BigEndian.PutUint64(b[i*32+24:], v)
			}
			err := types.ValidateUltraHonkVKey(b)
			if tc.ok {
				require.NoError(t, err)
				require.Equal(t, tc.inputs-8, types.UltraHonkPublicInputs(b))
			} else {
				require.ErrorIs(t, err, types.ErrInvalidVKey)
			}
		})
	}
	for i := range 3 {
		b := bytes.Clone(key)
		b[i*32+23] = 1
		require.ErrorIs(t, types.ValidateUltraHonkVKey(b), types.ErrInvalidVKey)
	}
}

func TestUltraHonkVKeyCommitments(t *testing.T) {
	key, err := os.ReadFile("../keeper/testdata/barretenberg/vk")
	require.NoError(t, err)
	// Replace the last commitment to exercise the entire point loop.
	point := key[len(key)-128:]
	clear(point)
	require.NoError(t, types.ValidateUltraHonkVKey(key)) // Infinity.
	point[31], point[95] = 1, 2
	require.NoError(t, types.ValidateUltraHonkVKey(key)) // BN254 generator.
	point[95] = 3
	require.ErrorIs(t, types.ValidateUltraHonkVKey(key), types.ErrInvalidVKey)
	point[95] = 2
	for _, pos := range []int{14, 48, 78, 112} {
		point[pos] = 1
		require.ErrorIs(t, types.ValidateUltraHonkVKey(key), types.ErrInvalidVKey)
		point[pos] = 0
	}
	// A coordinate congruent to 1 must not be reduced to the generator.
	modulus := fp.Modulus().Bytes()
	copy(point[15:32], modulus[15:])
	copy(point[49:64], modulus[:15])
	point[31]++
	require.ErrorIs(t, types.ValidateUltraHonkVKey(key), types.ErrInvalidVKey)
}
