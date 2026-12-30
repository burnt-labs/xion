package authenticator_test

import (
	"testing"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"

	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
	"github.com/burnt-labs/xion/x/abstractaccount/internal/parity"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// BenchmarkVerifyZKEmail measures native ZKEmail verification of the e2e
// transaction proof: the canonical-form parse, the DKIM key lookup and the
// Groth16 verification. GasZKEmail follows the classical schedules' rule
// (classical_bench_test.go), taking the slowest run of this benchmark and the
// fastest of BenchmarkSDKSecp256k1Verify: ceil(1,000 x t / t_ref), rounded
// up to the next multiple of 100. Run with:
//
//	go test -run '^$' -bench 'SDKSecp256k1Verify|VerifyZKEmail' -count 3 ./x/abstractaccount/authenticator/
func BenchmarkVerifyZKEmail(b *testing.B) {
	var c parity.Case
	for _, cc := range zkEmailCases(b) {
		if cc.ID == "testnet-1880:zkemail:valid" {
			c = cc
		}
	}
	if c.ID == "" {
		b.Fatal("no valid testnet-1880 ZKEmail case")
	}
	h := parity.New(b, []parity.Case{c})
	reg := zkEmailRegistry(h)
	v, ok := reg.Lookup(types.AuthenticatorZKEmail)
	if !ok {
		b.Fatal("no ZKEmail verifier")
	}
	a, err := authenticator.Parse(c.Authenticators["1"])
	if err != nil {
		b.Fatal(err)
	}
	profile := authenticator.Profile{Name: "testnet-1880", ZKEmail: true}
	// an infinite meter: the benchmark repeats the verification
	ctx := h.CaseContext(c).WithGasMeter(storetypes.NewInfiniteGasMeter())
	in := authenticator.Input{Ctx: ctx, Profile: profile, SignMode: signingtypes.SignMode_SIGN_MODE_DIRECT, SignBytes: c.SignBytes}
	if outcome, reason := v.Verify(in, a, c.CredBytes[1:]); outcome != authenticator.OutcomeAccept {
		b.Fatalf("benchmark input does not verify: %s", reason)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		v.Verify(in, a, c.CredBytes[1:])
	}
}
