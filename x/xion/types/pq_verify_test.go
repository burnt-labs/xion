package types_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/burnt-labs/xion/internal/pqverify"
	"github.com/burnt-labs/xion/x/xion/types"
)

func TestPQSignatureAlgorithmToPQVerify(t *testing.T) {
	cases := map[types.PQSignatureAlgorithm]struct {
		want pqverify.Algorithm
		ok   bool
	}{
		types.PQSignatureAlgorithm_PQ_SIGNATURE_ALGORITHM_UNSPECIFIED:        {pqverify.AlgorithmUnspecified, false},
		types.PQSignatureAlgorithm_PQ_SIGNATURE_ALGORITHM_ML_DSA_65:          {pqverify.MLDSA65, true},
		types.PQSignatureAlgorithm_PQ_SIGNATURE_ALGORITHM_SLH_DSA_SHA2_128S:  {pqverify.SLHDSASHA2128s, true},
		types.PQSignatureAlgorithm_PQ_SIGNATURE_ALGORITHM_SLH_DSA_SHAKE_128S: {pqverify.SLHDSASHAKE128s, true},
		types.PQSignatureAlgorithm(42):                                       {pqverify.AlgorithmUnspecified, false},
	}
	for alg, want := range cases {
		got, ok := alg.ToPQVerify()
		require.Equal(t, want.ok, ok, alg.String())
		require.Equal(t, want.want, got, alg.String())
	}

	// Every defined proto value other than UNSPECIFIED maps to a verifier
	// algorithm, so a new enum value cannot ship without a mapping.
	for v := range types.PQSignatureAlgorithm_name {
		alg := types.PQSignatureAlgorithm(v)
		_, ok := alg.ToPQVerify()
		require.Equal(t, alg != types.PQSignatureAlgorithm_PQ_SIGNATURE_ALGORITHM_UNSPECIFIED, ok, alg.String())
	}
}

func TestPQVerifyErrors(t *testing.T) {
	require.Equal(t, uint32(8), types.ErrInvalidPQVerifyRequest.ABCICode())
	require.Equal(t, uint32(9), types.ErrPQVerifyInputTooLarge.ABCICode())
	require.Equal(t, types.DefaultCodespace, types.ErrInvalidPQVerifyRequest.Codespace())
	require.Equal(t, types.DefaultCodespace, types.ErrPQVerifyInputTooLarge.Codespace())
}
