package e2e_xion

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	wasmtestdata "github.com/CosmWasm/wasmd/x/wasm/keeper/testdata"
	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/cloudflare/circl/sign/slhdsa"
	"github.com/stretchr/testify/require"

	"github.com/cosmos/gogoproto/proto"
	interchaintest "github.com/cosmos/interchaintest/v11"

	"cosmossdk.io/math"

	"github.com/burnt-labs/xion/e2e_tests/testlib"
	xiontypes "github.com/burnt-labs/xion/x/xion/types"
)

// TestXionPQVerifyQuery stores wasmd's reflect contract on a real node and has
// it call /xion.v1.Query/VerifyPQSignature over QueryRequest::Stargate, the
// way a CosmWasm contract verifies an ML-DSA-65, SLH-DSA-SHA2-128s or
// SLH-DSA-SHAKE-128s signature on chain.
func TestXionPQVerifyQuery(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in short mode")
	}
	t.Parallel()
	ctx := t.Context()

	xion := testlib.BuildXionChainWithSpec(t, testlib.XionLocalChainSpec(t, 1, 0))
	user := interchaintest.GetAndFundTestUsers(t, ctx, "pq", math.NewInt(10_000_000_000), xion)[0]

	wasmPath := filepath.Join(t.TempDir(), "reflect.wasm")
	require.NoError(t, os.WriteFile(wasmPath, wasmtestdata.ReflectContractWasm(), 0o600))
	codeID, err := xion.StoreContract(ctx, user.KeyName(), wasmPath)
	require.NoError(t, err)
	contract, err := xion.InstantiateContract(ctx, user.KeyName(), codeID, "{}", true)
	require.NoError(t, err)
	t.Logf("reflect contract %s (code %s)", contract, codeID)

	verify := func(req *xiontypes.QueryVerifyPQSignatureRequest) string {
		data, err := proto.Marshal(req)
		require.NoError(t, err)
		// {"chain":{"request":{"stargate":{"path":…,"data":<base64>}}}}, the
		// reflect contract's ReflectQueryMsg with a wasmvm StargateQuery.
		q := map[string]any{"chain": map[string]any{"request": map[string]any{
			"stargate": map[string]any{"path": "/xion.v1.Query/VerifyPQSignature", "data": data},
		}}}
		var resp struct {
			Data wasmtestdata.ChainResponse `json:"data"`
		}
		require.NoError(t, xion.QueryContract(ctx, contract, q, &resp))
		return string(resp.Data.Data)
	}

	msg := []byte("xion pq verify e2e")

	t.Run("ML-DSA-65", func(t *testing.T) {
		pk, sk, err := mldsa65.GenerateKey(nil)
		require.NoError(t, err)
		pkb, err := pk.MarshalBinary()
		require.NoError(t, err)
		sig := make([]byte, mldsa65.SignatureSize)
		require.NoError(t, mldsa65.SignTo(sk, msg, nil, false, sig))
		req := &xiontypes.QueryVerifyPQSignatureRequest{
			Algorithm: xiontypes.PQSignatureAlgorithm_PQ_SIGNATURE_ALGORITHM_ML_DSA_65,
			PublicKey: pkb, Message: msg, Signature: sig,
		}
		require.JSONEq(t, `{"verified":true}`, verify(req))

		tampered := *req
		tampered.Signature = bytes.Clone(sig)
		tampered.Signature[100] ^= 0x01
		require.JSONEq(t, `{"verified":false}`, verify(&tampered))

		cx := []byte("xion")
		withCtx := make([]byte, mldsa65.SignatureSize)
		require.NoError(t, mldsa65.SignTo(sk, msg, cx, false, withCtx))
		require.JSONEq(t, `{"verified":true}`, verify(&xiontypes.QueryVerifyPQSignatureRequest{
			Algorithm: xiontypes.PQSignatureAlgorithm_PQ_SIGNATURE_ALGORITHM_ML_DSA_65,
			PublicKey: pkb, Message: msg, Signature: withCtx, Context: cx,
		}))
	})

	for _, tc := range []struct {
		name string
		alg  xiontypes.PQSignatureAlgorithm
		id   slhdsa.ID
	}{
		{"SLH-DSA-SHA2-128s", xiontypes.PQSignatureAlgorithm_PQ_SIGNATURE_ALGORITHM_SLH_DSA_SHA2_128S, slhdsa.SHA2_128s},
		{"SLH-DSA-SHAKE-128s", xiontypes.PQSignatureAlgorithm_PQ_SIGNATURE_ALGORITHM_SLH_DSA_SHAKE_128S, slhdsa.SHAKE_128s},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pk, sk, err := slhdsa.GenerateKey(nil, tc.id)
			require.NoError(t, err)
			pkb, err := pk.MarshalBinary()
			require.NoError(t, err)
			sig, err := slhdsa.SignDeterministic(&sk, slhdsa.NewMessage(msg), nil)
			require.NoError(t, err)
			require.JSONEq(t, `{"verified":true}`, verify(&xiontypes.QueryVerifyPQSignatureRequest{
				Algorithm: tc.alg, PublicKey: pkb, Message: msg, Signature: sig,
			}))
		})
	}
}
