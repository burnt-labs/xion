package keeper_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/burnt-labs/xion/x/zk/types"
)

func TestUltraHonkPublicInputCount(t *testing.T) {
	vk, proof, inputs := loadBarretenbergTestdata(t)
	f := SetupTest(t)
	_, err := f.k.AddVKey(f.ctx, f.govModAddr, "key", vk, "d", types.ProofSystem_PROOF_SYSTEM_ULTRA_HONK_ZK)
	require.NoError(t, err)
	require.Equal(t, uint64(len(inputs)/32), types.UltraHonkPublicInputs(vk))

	for name, tc := range map[string]struct {
		inputs, proof []byte
		verified      bool
	}{
		"expected count": {inputs, proof, true},
		"too few":        {nil, proof, false},
		"too many":       {append(bytes.Clone(inputs), make([]byte, 32)...), proof, false},
		// The proof is not parsed for a wrong count, so there is no error.
		"wrong count and short proof": {nil, proof[:32], false},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := f.queryServer.ProofVerifyUltraHonk(f.ctx, &types.QueryVerifyUltraHonkRequest{Proof: tc.proof, PublicInputs: tc.inputs, VkeyName: "key"})
			require.NoError(t, err)
			require.Equal(t, tc.verified, res.Verified)
		})
	}
}
