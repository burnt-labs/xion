package wasmbinding_test

import (
	"time"

	wasmvmtypes "github.com/CosmWasm/wasmvm/v3/types"
	"github.com/golang-jwt/jwt/v5"

	"github.com/cosmos/gogoproto/proto"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"

	wasmbinding "github.com/burnt-labs/xion/wasmbindings"
	jwktypes "github.com/burnt-labs/xion/x/jwk/types"
)

// TestJWKValidateJWTNumericClaimAndGas runs ValidateJWT through the Stargate
// querier with a numeric private claim and checks the claim value and the
// verification gas charged to the caller.
func (suite *StargateTestSuite) TestJWKValidateJWTNumericClaimAndGas() {
	suite.SetupTest()
	SetUpAudience(suite)

	privKey, err := wasmbinding.SetupKeys()
	suite.Require().NoError(err)

	now := time.Now()
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss":   "test-aud",
		"sub":   "subject",
		"aud":   "test-aud",
		"exp":   now.Add(5 * time.Minute).Unix(),
		"nbf":   now.Add(-5 * time.Second).Unix(),
		"iat":   now.Add(-5 * time.Second).Unix(),
		"count": 123123,
	})
	signed, err := token.SignedString(privKey)
	suite.Require().NoError(err)

	bz, err := proto.Marshal(&jwktypes.QueryValidateJWTRequest{
		Aud:      "test-aud",
		Sub:      "subject",
		SigBytes: signed,
	})
	suite.Require().NoError(err)

	ctx := suite.ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
	querier := wasmbinding.StargateQuerier(*suite.app.GRPCQueryRouter(), suite.app.AppCodec())
	respBz, err := querier(ctx, &wasmvmtypes.StargateQuery{
		Path: "/xion.jwk.v1.Query/ValidateJWT",
		Data: bz,
	})
	suite.Require().NoError(err)
	aud, found := suite.app.JwkKeeper.GetAudience(suite.ctx, "test-aud")
	suite.Require().True(found)
	suite.Require().GreaterOrEqual(ctx.GasMeter().GasConsumed(), uint64(1_000+len(signed)+len(aud.Key)))

	var resp jwktypes.QueryValidateJWTResponse
	suite.Require().NoError(suite.app.AppCodec().UnmarshalJSON(respBz, &resp))
	claims := map[string]string{}
	for _, c := range resp.PrivateClaims {
		claims[c.Key] = c.Value
	}
	suite.Require().Equal("123123", claims["count"])
}
