package keeper_test

import (
	"encoding/binary"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/burnt-labs/xion/x/zk/types"
)

// gnarkWitness builds a serialized gnark public witness with the given header
// fields followed by payload.
func gnarkWitness(nbPublic, nbSecret, vectorLen uint32, payload []byte) []byte {
	out := make([]byte, 12, 12+len(payload))
	binary.BigEndian.PutUint32(out[0:4], nbPublic)
	binary.BigEndian.PutUint32(out[4:8], nbSecret)
	binary.BigEndian.PutUint32(out[8:12], vectorLen)
	return append(out, payload...)
}

func TestVerifyGnarkWitnessHeaderChecked(t *testing.T) {
	f := SetupTest(t)
	vkeyBytes, proofBytes, publicInputBytes := loadGnarkTestdata(t)
	element := publicInputBytes[12:]
	require.Len(t, element, 32, "fixture holds one public input")

	t.Run("fixture still verifies", func(t *testing.T) {
		verified, err := f.k.VerifyGnark(f.ctx, proofBytes, vkeyBytes, publicInputBytes)
		require.NoError(t, err)
		require.True(t, verified)
	})

	cases := []struct {
		name    string
		witness []byte
		errMsg  string
	}{
		{"header too short", publicInputBytes[:11], "shorter than"},
		{"more inputs than the key", gnarkWitness(2, 0, 2, append(append([]byte{}, element...), element...)), "verifying key expects 1"},
		{"no inputs", gnarkWitness(0, 0, 0, nil), "verifying key expects 1"},
		{"vector longer than public count", gnarkWitness(1, 1, 2, append(append([]byte{}, element...), element...)), "declares 2 elements"},
		{"payload shorter than declared", gnarkWitness(1, 0, 1, element[:31]), "payload bytes"},
		{"trailing bytes", append(append([]byte{}, publicInputBytes...), 0), "payload bytes"},
		{"huge declared length", gnarkWitness(1, 0, 0xFFFFFFFF, element), "declares 4294967295 elements"},
		{"huge declared public count", gnarkWitness(0xFFFFFFFF, 0, 0xFFFFFFFF, element), "verifying key expects 1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			verified, err := f.k.VerifyGnark(f.ctx, proofBytes, vkeyBytes, tc.witness)
			require.False(t, verified)
			require.ErrorIs(t, err, types.ErrInvalidRequest)
			require.ErrorContains(t, err, "failed to unmarshal public inputs")
			require.ErrorContains(t, err, tc.errMsg)
		})
	}
}

// TestVerifyGnarkHugeDeclaredLengthAllocationBounded checks that a witness
// header declaring billions of elements is rejected without the decoder
// allocating a buffer for them.
func TestVerifyGnarkHugeDeclaredLengthAllocationBounded(t *testing.T) {
	f := SetupTest(t)
	vkeyBytes, proofBytes, publicInputBytes := loadGnarkTestdata(t)
	witness := gnarkWitness(1, 0, 0xFFFFFFFF, publicInputBytes[12:])

	// Warm up so one-time initialisation is not counted.
	_, _ = f.k.VerifyGnark(f.ctx, proofBytes, vkeyBytes, witness)

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	verified, err := f.k.VerifyGnark(f.ctx, proofBytes, vkeyBytes, witness)
	runtime.ReadMemStats(&after)

	require.False(t, verified)
	require.ErrorIs(t, err, types.ErrInvalidRequest)
	const limit = 8 << 20 // the unchecked decoder would reserve gigabytes
	require.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(limit))
}

func TestProofVerifyGnarkRejectsMismatchedWitness(t *testing.T) {
	f := SetupTest(t)
	vkeyBytes, proofBytes, publicInputBytes := loadGnarkTestdata(t)
	_, err := f.k.AddVKey(f.ctx, f.govModAddr, "gnark_witness_header", vkeyBytes, "", types.ProofSystem_PROOF_SYSTEM_GROTH16_GNARK)
	require.NoError(t, err)

	resp, err := f.queryServer.ProofVerifyGnark(f.ctx, &types.QueryVerifyGnarkRequest{
		Proof:        proofBytes,
		PublicInputs: publicInputBytes,
		VkeyName:     "gnark_witness_header",
	})
	require.NoError(t, err)
	require.True(t, resp.Verified)

	_, err = f.queryServer.ProofVerifyGnark(f.ctx, &types.QueryVerifyGnarkRequest{
		Proof:        proofBytes,
		PublicInputs: gnarkWitness(1, 0, 0xFFFFFFFF, publicInputBytes[12:]),
		VkeyName:     "gnark_witness_header",
	})
	require.ErrorIs(t, err, types.ErrInvalidRequest)
	require.ErrorContains(t, err, "declares 4294967295 elements")
}

func TestProofVerifyRejectsWrongInputCount(t *testing.T) {
	f := SetupTest(t)
	_, err := f.k.AddVKey(f.ctx, f.govModAddr, "email_auth_circuit", vkeyData, "", types.ProofSystem_PROOF_SYSTEM_GROTH16)
	require.NoError(t, err)

	// A key whose IC points are not on the curve: converting it fails, so a
	// count error here shows the request was rejected before conversion.
	badPointsVKey := []byte(`{
		"protocol": "groth16",
		"curve": "bn128",
		"nPublic": 2,
		"vk_alpha_1": ["1", "2", "1"],
		"vk_beta_2": [["3", "4"], ["5", "6"], ["1", "0"]],
		"vk_gamma_2": [["7", "8"], ["9", "10"], ["1", "0"]],
		"vk_delta_2": [["11", "12"], ["13", "14"], ["1", "0"]],
		"IC": [
			["15", "16", "1"],
			["17", "18", "1"],
			["19", "20", "1"]
		]
	}`)
	_, err = f.k.AddVKey(f.ctx, f.govModAddr, "bad_points", badPointsVKey, "", types.ProofSystem_PROOF_SYSTEM_GROTH16)
	require.NoError(t, err)

	t.Run("fixture still verifies", func(t *testing.T) {
		resp, err := f.queryServer.ProofVerify(f.ctx, &types.QueryVerifyRequest{
			Proof:        proofData,
			PublicInputs: publicInputs,
			VkeyName:     "email_auth_circuit",
		})
		require.NoError(t, err)
		require.True(t, resp.Verified)
	})

	cases := []struct {
		name   string
		vkey   string
		inputs []string
		errMsg string
	}{
		{"one input short", "email_auth_circuit", publicInputs[:len(publicInputs)-1], "got 87 public inputs, verification key expects 88"},
		{"one input extra", "email_auth_circuit", append(append([]string{}, publicInputs...), "1"), "got 89 public inputs, verification key expects 88"},
		{"fewer than key before conversion", "bad_points", []string{"1"}, "got 1 public inputs, verification key expects 2"},
		{"more than key before conversion", "bad_points", []string{"1", "2", "3"}, "got 3 public inputs, verification key expects 2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := f.queryServer.ProofVerify(f.ctx, &types.QueryVerifyRequest{
				Proof:        proofData,
				PublicInputs: tc.inputs,
				VkeyName:     tc.vkey,
			})
			require.Nil(t, resp)
			require.ErrorIs(t, err, types.ErrInvalidRequest)
			require.ErrorContains(t, err, tc.errMsg)
		})
	}
}
