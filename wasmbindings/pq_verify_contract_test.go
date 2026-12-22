package wasmbinding_test

import (
	"bytes"
	"encoding/json"

	wasmkeeper "github.com/CosmWasm/wasmd/x/wasm/keeper"
	wasmtestdata "github.com/CosmWasm/wasmd/x/wasm/keeper/testdata"
	wasmvmtypes "github.com/CosmWasm/wasmvm/v3/types"
	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/cloudflare/circl/sign/slhdsa"

	"github.com/cosmos/gogoproto/proto"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"

	xionapp "github.com/burnt-labs/xion/app"
	xiontypes "github.com/burnt-labs/xion/x/xion/types"
)

const pqVerifyPath = "/xion.v1.Query/VerifyPQSignature"

// TestPQVerifyThroughReflectContract calls VerifyPQSignature from a real
// CosmWasm contract (wasmd's reflect contract forwards raw chain queries) over
// both QueryRequest::Stargate and QueryRequest::Grpc, and checks that the
// verification gas is charged to the calling contract.
func (suite *StargateTestSuite) TestPQVerifyThroughReflectContract() {
	suite.SetupTest()
	app, ctx := suite.app, suite.ctx
	creator := xionapp.RandomAccAddress()
	ck := wasmkeeper.NewGovPermissionKeeper(app.WasmKeeper)
	codeID, _, err := ck.Create(ctx, creator, wasmtestdata.ReflectContractWasm(), nil)
	suite.Require().NoError(err)
	contract, _, err := ck.Instantiate(ctx, codeID, creator, nil, []byte("{}"), "pq-reflect", nil)
	suite.Require().NoError(err)

	chain := func(ctx sdk.Context, r wasmvmtypes.QueryRequest) ([]byte, error) {
		bz, err := json.Marshal(wasmtestdata.ReflectQueryMsg{Chain: &wasmtestdata.ChainQuery{Request: &r}})
		suite.Require().NoError(err)
		res, err := app.WasmKeeper.QuerySmart(ctx, contract, bz)
		if err != nil {
			return nil, err
		}
		var cr wasmtestdata.ChainResponse
		suite.Require().NoError(json.Unmarshal(res, &cr))
		return cr.Data, nil
	}
	stargate := func(ctx sdk.Context, req *xiontypes.QueryVerifyPQSignatureRequest) ([]byte, error) {
		data, err := proto.Marshal(req)
		suite.Require().NoError(err)
		return chain(ctx, wasmvmtypes.QueryRequest{Stargate: &wasmvmtypes.StargateQuery{Path: pqVerifyPath, Data: data}})
	}

	msg := []byte("xion pq verify")

	mpk, msk, err := mldsa65.GenerateKey(nil)
	suite.Require().NoError(err)
	mpkb, err := mpk.MarshalBinary()
	suite.Require().NoError(err)
	msig := make([]byte, mldsa65.SignatureSize)
	suite.Require().NoError(mldsa65.SignTo(msk, msg, nil, false, msig))
	mldsaReq := &xiontypes.QueryVerifyPQSignatureRequest{
		Algorithm: xiontypes.PQSignatureAlgorithm_PQ_SIGNATURE_ALGORITHM_ML_DSA_65,
		PublicKey: mpkb, Message: msg, Signature: msig,
	}

	slhRequest := func(alg xiontypes.PQSignatureAlgorithm, id slhdsa.ID) *xiontypes.QueryVerifyPQSignatureRequest {
		pk, sk, err := slhdsa.GenerateKey(nil, id)
		suite.Require().NoError(err)
		pkb, err := pk.MarshalBinary()
		suite.Require().NoError(err)
		sig, err := slhdsa.SignDeterministic(&sk, slhdsa.NewMessage(msg), nil)
		suite.Require().NoError(err)
		return &xiontypes.QueryVerifyPQSignatureRequest{Algorithm: alg, PublicKey: pkb, Message: msg, Signature: sig}
	}

	// Stargate, valid ML-DSA-65.
	out, err := stargate(ctx, mldsaReq)
	suite.Require().NoError(err)
	suite.Require().JSONEq(`{"verified":true}`, string(out))

	// Stargate, tampered signature: a result, not an error.
	tampered := *mldsaReq
	tampered.Signature = bytes.Clone(msig)
	tampered.Signature[100] ^= 0x01
	out, err = stargate(ctx, &tampered)
	suite.Require().NoError(err)
	suite.Require().JSONEq(`{"verified":false}`, string(out))

	// Stargate, valid SLH-DSA-SHA2-128s and SLH-DSA-SHAKE-128s.
	for _, req := range []*xiontypes.QueryVerifyPQSignatureRequest{
		slhRequest(xiontypes.PQSignatureAlgorithm_PQ_SIGNATURE_ALGORITHM_SLH_DSA_SHA2_128S, slhdsa.SHA2_128s),
		slhRequest(xiontypes.PQSignatureAlgorithm_PQ_SIGNATURE_ALGORITHM_SLH_DSA_SHAKE_128S, slhdsa.SHAKE_128s),
	} {
		out, err = stargate(ctx, req)
		suite.Require().NoError(err, req.Algorithm.String())
		suite.Require().JSONEq(`{"verified":true}`, string(out), req.Algorithm.String())
	}

	// Grpc returns the protobuf-encoded response.
	data, err := proto.Marshal(mldsaReq)
	suite.Require().NoError(err)
	out, err = chain(ctx, wasmvmtypes.QueryRequest{Grpc: &wasmvmtypes.GrpcQuery{Path: pqVerifyPath, Data: data}})
	suite.Require().NoError(err)
	var grpcResp xiontypes.QueryVerifyPQSignatureResponse
	suite.Require().NoError(proto.Unmarshal(out, &grpcResp))
	suite.Require().True(grpcResp.Verified)

	// A malformed request reaches the contract as an error.
	unspecified := *mldsaReq
	unspecified.Algorithm = xiontypes.PQSignatureAlgorithm_PQ_SIGNATURE_ALGORITHM_UNSPECIFIED
	_, err = stargate(ctx, &unspecified)
	suite.Require().Error(err)

	// The verification gas is charged to the calling contract. Request B is
	// request A with the algorithm switched to SLH-DSA-SHA2-128s: same input
	// lengths (so it returns verified=false), base gas 2,500 instead of 1,000.
	gasOf := func(req *xiontypes.QueryVerifyPQSignatureRequest) uint64 {
		gctx := ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		_, err := stargate(gctx, req)
		suite.Require().NoError(err)
		return gctx.GasMeter().GasConsumed()
	}
	switched := *mldsaReq
	switched.Algorithm = xiontypes.PQSignatureAlgorithm_PQ_SIGNATURE_ALGORITHM_SLH_DSA_SHA2_128S
	gasA, gasB := gasOf(mldsaReq), gasOf(&switched)
	suite.T().Logf("contract query gas: ML-DSA-65 %d, same bytes as SLH-DSA-SHA2-128s %d, diff %d", gasA, gasB, gasB-gasA)
	suite.Require().GreaterOrEqual(gasB-gasA, uint64(1400))
	suite.Require().LessOrEqual(gasB-gasA, uint64(1600))
}
