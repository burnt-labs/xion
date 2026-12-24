package types

import "github.com/burnt-labs/xion/internal/pqverify"

// ToPQVerify maps the proto algorithm to the verifier's algorithm. It returns
// false for PQ_SIGNATURE_ALGORITHM_UNSPECIFIED and any unknown value.
func (a PQSignatureAlgorithm) ToPQVerify() (pqverify.Algorithm, bool) {
	switch a {
	case PQSignatureAlgorithm_PQ_SIGNATURE_ALGORITHM_ML_DSA_65:
		return pqverify.MLDSA65, true
	case PQSignatureAlgorithm_PQ_SIGNATURE_ALGORITHM_SLH_DSA_SHA2_128S:
		return pqverify.SLHDSASHA2128s, true
	case PQSignatureAlgorithm_PQ_SIGNATURE_ALGORITHM_SLH_DSA_SHAKE_128S:
		return pqverify.SLHDSASHAKE128s, true
	default:
		return pqverify.AlgorithmUnspecified, false
	}
}
