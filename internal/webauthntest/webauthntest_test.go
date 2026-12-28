package webauthntest_test

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"

	sdktypes "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/internal/webauthntest"
	"github.com/burnt-labs/xion/x/xion/types"
)

func TestAuthenticatorsProduceVerifiableAssertions(t *testing.T) {
	ctx := sdktypes.NewContext(nil, cmtproto.Header{Time: time.Unix(1_800_000_000, 0)}, false, nil)
	challenge := base64.RawURLEncoding.EncodeToString([]byte("challenge"))
	const origin = "https://xion.test"

	for name, a := range map[string]*webauthntest.Authenticator{
		"ES256 random": webauthntest.NewES256(t, nil),
		"ES256 seeded": webauthntest.NewES256(t, []byte("seed")),
		"RS256":        webauthntest.NewRS256(t, 2048),
		"RS256 e=3":    webauthntest.NewRS256WithExponent(t, 2048, 3),
		"ES384":        webauthntest.NewES384(t),
		"ES512":        webauthntest.NewES512(t),
		"EdDSA":        webauthntest.NewEdDSA(t),
	} {
		t.Run(name, func(t *testing.T) {
			assertion := a.Assertion(challenge, origin, map[string]any{"extra": "field"})
			require.NoError(t, types.VerifyWebAuthnAssertion(ctx, origin, "xion1a", challenge, a.Credential(), assertion))
			require.Error(t, types.VerifyWebAuthnAssertion(ctx, origin, "xion1a", challenge, a.Credential(), webauthntest.CorruptSignature(t, assertion)))
		})
	}
}

func TestSeededES256IsDeterministic(t *testing.T) {
	require.Equal(t, webauthntest.NewES256(t, []byte("seed")).Credential(), webauthntest.NewES256(t, []byte("seed")).Credential())
	require.Equal(t,
		webauthntest.NewES256(t, []byte("seed")).Assertion("c", "https://xion.test", nil),
		webauthntest.NewES256(t, []byte("seed")).Assertion("c", "https://xion.test", nil))
	require.NotEqual(t, webauthntest.NewES256(t, []byte("seed")).Credential(), webauthntest.NewES256(t, []byte("other")).Credential())
}
