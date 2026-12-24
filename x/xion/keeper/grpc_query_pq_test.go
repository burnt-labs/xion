package keeper

import (
	"bytes"
	"testing"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/cloudflare/circl/sign/slhdsa"
	"github.com/stretchr/testify/require"

	sdkmldsa65 "github.com/cosmos/cosmos-sdk/crypto/keys/mldsa65"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	"github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/internal/gaspanic"
	"github.com/burnt-labs/xion/x/xion/types"
)

const (
	pqMLDSA    = types.PQSignatureAlgorithm_PQ_SIGNATURE_ALGORITHM_ML_DSA_65
	pqSLHSHA2  = types.PQSignatureAlgorithm_PQ_SIGNATURE_ALGORITHM_SLH_DSA_SHA2_128S
	pqSLHSHAKE = types.PQSignatureAlgorithm_PQ_SIGNATURE_ALGORITHM_SLH_DSA_SHAKE_128S
)

func pqTestKeeper(t *testing.T) (Keeper, sdk.Context) {
	t.Helper()
	key := storetypes.NewKVStoreKey(types.StoreKey)
	testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test"))
	return Keeper{storeKey: key}, testCtx.Ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
}

func mldsaRequest(t *testing.T, msg, ctx []byte) *types.QueryVerifyPQSignatureRequest {
	t.Helper()
	pk, sk, err := mldsa65.GenerateKey(nil)
	require.NoError(t, err)
	pkb, err := pk.MarshalBinary()
	require.NoError(t, err)
	sig := make([]byte, mldsa65.SignatureSize)
	require.NoError(t, mldsa65.SignTo(sk, msg, ctx, false, sig))
	return &types.QueryVerifyPQSignatureRequest{Algorithm: pqMLDSA, PublicKey: pkb, Message: msg, Signature: sig, Context: ctx}
}

func slhRequest(t *testing.T, alg types.PQSignatureAlgorithm, id slhdsa.ID, msg []byte) *types.QueryVerifyPQSignatureRequest {
	t.Helper()
	pk, sk, err := slhdsa.GenerateKey(nil, id)
	require.NoError(t, err)
	pkb, err := pk.MarshalBinary()
	require.NoError(t, err)
	sig, err := slhdsa.SignDeterministic(&sk, slhdsa.NewMessage(msg), nil)
	require.NoError(t, err)
	return &types.QueryVerifyPQSignatureRequest{Algorithm: alg, PublicKey: pkb, Message: msg, Signature: sig}
}

// runPQ calls VerifyPQSignature and returns the response, error and gas charged.
func runPQ(k Keeper, ctx sdk.Context, req *types.QueryVerifyPQSignatureRequest) (*types.QueryVerifyPQSignatureResponse, uint64, error) {
	before := ctx.GasMeter().GasConsumed()
	resp, err := k.VerifyPQSignature(ctx, req)
	return resp, ctx.GasMeter().GasConsumed() - before, err
}

func TestVerifyPQSignature(t *testing.T) {
	k, ctx := pqTestKeeper(t)
	msg := bytes.Repeat([]byte{0xA5}, 32)
	mreq := mldsaRequest(t, msg, nil)

	t.Run("ML-DSA-65 valid", func(t *testing.T) {
		resp, gas, err := runPQ(k, ctx, mreq)
		require.NoError(t, err)
		require.True(t, resp.Verified)
		require.Equal(t, uint64(6293), gas)
	})

	t.Run("ML-DSA-65 tampered signature pays the same", func(t *testing.T) {
		req := *mreq
		req.Signature = bytes.Clone(mreq.Signature)
		req.Signature[100] ^= 0x01
		resp, gas, err := runPQ(k, ctx, &req)
		require.NoError(t, err)
		require.False(t, resp.Verified)
		require.Equal(t, uint64(6293), gas)
	})

	t.Run("ML-DSA-65 truncated public key", func(t *testing.T) {
		req := *mreq
		req.PublicKey = mreq.PublicKey[:len(mreq.PublicKey)-1]
		resp, gas, err := runPQ(k, ctx, &req)
		require.NoError(t, err)
		require.False(t, resp.Verified)
		require.Equal(t, uint64(6292), gas)
	})

	for _, tc := range []struct {
		name string
		alg  types.PQSignatureAlgorithm
		id   slhdsa.ID
		gas  uint64
	}{
		{"SLH-DSA-SHA2-128s", pqSLHSHA2, slhdsa.SHA2_128s, 10420},
		{"SLH-DSA-SHAKE-128s", pqSLHSHAKE, slhdsa.SHAKE_128s, 14920},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sreq := slhRequest(t, tc.alg, tc.id, msg)
			resp, gas, err := runPQ(k, ctx, sreq)
			require.NoError(t, err)
			require.True(t, resp.Verified)
			require.Equal(t, tc.gas, gas)

			req := *sreq
			req.Message = bytes.Clone(msg)
			req.Message[0] ^= 0x01
			resp, gas, err = runPQ(k, ctx, &req)
			require.NoError(t, err)
			require.False(t, resp.Verified)
			require.Equal(t, tc.gas, gas)
		})
	}

	t.Run("gas grows by the message bytes", func(t *testing.T) {
		req := mldsaRequest(t, bytes.Repeat([]byte{0xA5}, 32+1024), nil)
		resp, gas, err := runPQ(k, ctx, req)
		require.NoError(t, err)
		require.True(t, resp.Verified)
		require.Equal(t, uint64(6293+1024), gas)
	})

	t.Run("context", func(t *testing.T) {
		req := mldsaRequest(t, msg, []byte("xion"))
		resp, gas, err := runPQ(k, ctx, req)
		require.NoError(t, err)
		require.True(t, resp.Verified)
		require.Equal(t, uint64(6293+4), gas)

		wrong := *req
		wrong.Context = []byte("xiom")
		resp, _, err = runPQ(k, ctx, &wrong)
		require.NoError(t, err)
		require.False(t, resp.Verified)
	})

	t.Run("nil request", func(t *testing.T) {
		resp, gas, err := runPQ(k, ctx, nil)
		require.ErrorIs(t, err, types.ErrInvalidPQVerifyRequest)
		require.Nil(t, resp)
		require.Zero(t, gas)
	})

	t.Run("unsupported algorithm", func(t *testing.T) {
		for _, alg := range []types.PQSignatureAlgorithm{types.PQSignatureAlgorithm_PQ_SIGNATURE_ALGORITHM_UNSPECIFIED, types.PQSignatureAlgorithm(42)} {
			req := *mreq
			req.Algorithm = alg
			resp, gas, err := runPQ(k, ctx, &req)
			require.ErrorIs(t, err, types.ErrInvalidPQVerifyRequest, alg.String())
			require.Nil(t, resp)
			require.Zero(t, gas)
		}
	})

	t.Run("oversized inputs", func(t *testing.T) {
		mutate := map[string]func(r *types.QueryVerifyPQSignatureRequest){
			"message":    func(r *types.QueryVerifyPQSignatureRequest) { r.Message = make([]byte, 16385) },
			"context":    func(r *types.QueryVerifyPQSignatureRequest) { r.Context = make([]byte, 256) },
			"public key": func(r *types.QueryVerifyPQSignatureRequest) { r.PublicKey = make([]byte, 2049) },
			"signature":  func(r *types.QueryVerifyPQSignatureRequest) { r.Signature = make([]byte, 8193) },
		}
		for name, m := range mutate {
			req := *mreq
			m(&req)
			resp, gas, err := runPQ(k, ctx, &req)
			require.ErrorIs(t, err, types.ErrPQVerifyInputTooLarge, name)
			require.Nil(t, resp, name)
			require.Zero(t, gas, name)
		}
	})

	t.Run("out of gas propagates", func(t *testing.T) {
		limited := ctx.WithGasMeter(storetypes.NewGasMeter(6292))
		defer func() {
			r := recover()
			require.NotNil(t, r, "expected an out-of-gas panic")
			require.True(t, gaspanic.IsGasPanic(r), "panic %v is not a gas panic", r)
		}()
		_, _ = k.VerifyPQSignature(limited, mreq)
	})

	t.Run("SDK ML-DSA-65 key parity", func(t *testing.T) {
		priv, err := sdkmldsa65.GenPrivKey()
		require.NoError(t, err)
		sig, err := priv.Sign(msg)
		require.NoError(t, err)
		resp, _, err := runPQ(k, ctx, &types.QueryVerifyPQSignatureRequest{
			Algorithm: pqMLDSA, PublicKey: priv.PubKey().Bytes(), Message: msg, Signature: sig,
		})
		require.NoError(t, err)
		require.True(t, resp.Verified)
	})
}
