package parity

import (
	"testing"
)

// FuzzDifferential seeds f with the cases, applies mutate(c, data) per input and fails when the
// native side accepts an input the contract rejects. Contract out-of-gas inputs are skipped.
//
// mutate must keep Account, CodeChecksum, Authenticators and JWKAudiences of
// the seed: the harness imports the seeds' account state once, before
// fuzzing starts.
func FuzzDifferential(f *testing.F, seeds []Case, mutate func(c Case, data []byte) Case, native NativeFunc) {
	f.Helper()
	if len(seeds) == 0 {
		f.Fatal("FuzzDifferential needs at least one seed case")
	}

	h := New(f, seeds)
	for i := range seeds {
		f.Add(uint16(i), []byte{})                       //nolint:gosec // seeds are few
		f.Add(uint16(i), []byte{0x00, 0x01, 0x02, 0x03}) //nolint:gosec // seeds are few
	}

	f.Fuzz(func(t *testing.T, idx uint16, data []byte) {
		seed := seeds[int(idx)%len(seeds)]
		c := mutate(seed, data)
		if c.Account != seed.Account || c.CodeChecksum != seed.CodeChecksum {
			t.Fatalf("mutate changed the account or code of seed %s", seed.ID)
		}

		accept, outOfGas, err := h.ContractVerdict(c)
		if outOfGas {
			t.Skip("contract out of gas")
		}
		if native(h.CaseContext(c), c) && !accept {
			t.Fatalf("native accepts an input the contract rejects (seed %s, source %s): %v", seed.ID, seed.Source, err)
		}
	})
}
