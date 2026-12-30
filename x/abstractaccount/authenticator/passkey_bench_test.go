package authenticator_test

import (
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"

	"github.com/burnt-labs/xion/internal/webauthntest"
	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
)

// BenchmarkVerifyPasskey times native passkey verification of an ES256
// assertion, envelope included. Its gas is WebAuthnVerifyGas, priced by the
// x/xion WebAuthn benchmarks against the SDK's secp256k1 check.
func BenchmarkVerifyPasskey(b *testing.B) {
	const rp = "https://xion.test"
	wa := webauthntest.NewES256(b, []byte("passkey benchmark"))
	stored, err := json.Marshal(map[string]any{"Passkey": map[string]any{"url": rp, "passkey": wa.Credential()}})
	require.NoError(b, err)
	a, err := authenticator.Parse(stored)
	require.NoError(b, err)
	checksum, err := hex.DecodeString("6fd7aa76aa9ed8e6f55d16093ee64611ccfb9743ac5a07b71ad4acb342af0ebf") // mainnet-55
	require.NoError(b, err)
	profile, ok := authenticator.ProfileForChecksum(checksum)
	require.True(b, ok)

	signBytes := []byte("benchmark sign bytes")
	in := authenticator.Input{
		Ctx:       sdk.NewContext(nil, cmtproto.Header{Time: time.Unix(1_800_000_000, 0)}, false, nil),
		Account:   sdk.AccAddress("passkey-bench-account"),
		Profile:   profile,
		SignMode:  signingtypes.SignMode_SIGN_MODE_DIRECT,
		SignBytes: signBytes,
		Cred:      append([]byte{0}, wa.Assertion(authenticator.PasskeyChallenge(signBytes), rp, nil)...),
	}
	lookup := func(uint8) (authenticator.Authenticator, bool, error) { return a, true, nil }
	reg := authenticator.NewRegistry(authenticator.Deps{})
	require.Equal(b, authenticator.OutcomeAccept, authenticator.VerifyBeforeTx(in, lookup, reg).Outcome)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if v := authenticator.VerifyBeforeTx(in, lookup, reg); v.Outcome != authenticator.OutcomeAccept {
			b.Fatal(v.Reason)
		}
	}
}
