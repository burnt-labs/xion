package keeper_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	moduletestutil "github.com/cosmos/cosmos-sdk/types/module/testutil"

	"github.com/burnt-labs/xion/x/zk/types"
)

// TestGenesisRoundTripEveryProofSystem exports a module holding one vkey of
// each proof system and imports the export into a fresh keeper through the
// AppModule genesis entry points. Live chains hold all three kinds (testnet
// "cube" is gnark Groth16, mainnet "dcap-ultrahonk-v1" is UltraHonk), so
// InitGenesis must validate each vkey against its own proof system.
func TestGenesisRoundTripEveryProofSystem(t *testing.T) {
	gnarkVK, _, _ := loadGnarkTestdata(t)
	ultraHonkVK, _, _ := loadBarretenbergTestdata(t)
	cdc := moduletestutil.MakeTestEncodingConfig().Codec

	src := SetupTest(t)
	want := map[string]struct {
		bytes []byte
		ps    types.ProofSystem
	}{
		"circom":    {createTestVKeyBytes("circom"), types.ProofSystem_PROOF_SYSTEM_GROTH16},
		"cube":      {gnarkVK, types.ProofSystem_PROOF_SYSTEM_GROTH16_GNARK},
		"ultrahonk": {ultraHonkVK, types.ProofSystem_PROOF_SYSTEM_ULTRA_HONK_ZK},
	}
	ids := map[string]uint64{}
	for _, name := range []string{"circom", "cube", "ultrahonk"} {
		id, err := src.k.AddVKey(src.ctx, src.govModAddr, name, want[name].bytes, name, want[name].ps)
		require.NoError(t, err)
		ids[name] = id
	}

	exported := src.appModule.ExportGenesis(src.ctx, cdc)

	dst := SetupTest(t)
	require.NotPanics(t, func() {
		dst.appModule.InitGenesis(dst.ctx, cdc, exported)
	})

	for name, w := range want {
		got, err := dst.k.GetVKeyByID(dst.ctx, ids[name])
		require.NoError(t, err, name)
		require.Equal(t, name, got.Name)
		require.Equal(t, w.ps, got.ProofSystem, name)
		require.Equal(t, w.bytes, got.KeyBytes, name)
	}
	require.Equal(t, exported, dst.appModule.ExportGenesis(dst.ctx, cdc), "second export differs from the first")
}

// TestInitGenesisRejectsVKeyOfAnotherProofSystem checks that validating by
// proof system still rejects bytes that don't parse as the declared system.
func TestInitGenesisRejectsVKeyOfAnotherProofSystem(t *testing.T) {
	gnarkVK, _, _ := loadGnarkTestdata(t)
	ultraHonkVK, _, _ := loadBarretenbergTestdata(t)

	for name, vk := range map[string]types.VKey{
		"gnark bytes declared circom":     {Name: "a", KeyBytes: gnarkVK, ProofSystem: types.ProofSystem_PROOF_SYSTEM_GROTH16},
		"gnark bytes with no system":      {Name: "b", KeyBytes: gnarkVK},
		"ultrahonk bytes declared gnark":  {Name: "c", KeyBytes: ultraHonkVK, ProofSystem: types.ProofSystem_PROOF_SYSTEM_GROTH16_GNARK},
		"circom bytes declared ultrahonk": {Name: "d", KeyBytes: createTestVKeyBytes("d"), ProofSystem: types.ProofSystem_PROOF_SYSTEM_ULTRA_HONK_ZK},
	} {
		t.Run(name, func(t *testing.T) {
			f := SetupTest(t)
			require.Panics(t, func() {
				f.k.InitGenesis(f.ctx, &types.GenesisState{Vkeys: []types.VKeyWithID{{Id: 1, Vkey: vk}}})
			})
		})
	}
}
