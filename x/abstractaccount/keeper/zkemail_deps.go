package keeper

import (
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
	dkimkeeper "github.com/burnt-labs/xion/x/dkim/keeper"
	dkimtypes "github.com/burnt-labs/xion/x/dkim/types"
	zktypes "github.com/burnt-labs/xion/x/zk/types"
)

// ZKEmailVerifier verifies ZKEmail credentials through x/dkim and x/zk, the
// same keeper functions the account code reaches with its
// /xion.dkim.v1.Query/Authenticate query. It implements
// authenticator.ZKEmailVerifier.
type ZKEmailVerifier struct {
	dkim dkimkeeper.Keeper
}

var _ authenticator.ZKEmailVerifier = ZKEmailVerifier{}

// NewZKEmailVerifier returns a ZKEmail verifier over the x/dkim keeper (and
// the x/zk keeper it holds).
func NewZKEmailVerifier(dkim dkimkeeper.Keeper) ZKEmailVerifier {
	return ZKEmailVerifier{dkim: dkim}
}

// VerifyZKEmail builds the request the account code sends for this
// credential (the unpadded URL-safe base64 of the sign bytes, the stored
// email salt and hosts, the re-serialized proof and the public inputs) and
// accepts only when x/dkim returns no error and reports the proof verified.
// The verifying key x/dkim is configured with must be a Groth16 key.
func (z ZKEmailVerifier) VerifyZKEmail(ctx sdk.Context, a authenticator.Authenticator, signBytes, sig []byte) (authenticator.Outcome, authenticator.Reason) {
	stored, err := authenticator.ParseZKEmailAuthenticator(a)
	if err != nil {
		return authenticator.OutcomeReject, authenticator.ReasonUnparseableAuthenticator
	}
	cred, err := authenticator.ParseZKEmailCredential(sig)
	if err != nil {
		return authenticator.OutcomeReject, authenticator.ReasonHardeningZKProof
	}

	params, err := z.dkim.GetParams(ctx)
	if err != nil {
		return authenticator.OutcomeReject, authenticator.ReasonZKEmailRejected
	}
	vkey, err := z.dkim.ZkKeeper.GetVKeyByID(ctx, params.VkeyIdentifier)
	if err != nil {
		return authenticator.OutcomeReject, authenticator.ReasonZKEmailRejected
	}
	switch vkey.ProofSystem {
	case zktypes.ProofSystem_PROOF_SYSTEM_UNSPECIFIED, zktypes.ProofSystem_PROOF_SYSTEM_GROTH16:
	default:
		return authenticator.OutcomeReject, authenticator.ReasonHardeningZKProof
	}

	res, err := dkimkeeper.NewQuerier(z.dkim).Authenticate(ctx, &dkimtypes.QueryAuthenticateRequest{
		TxBytes:           []byte(authenticator.ZKEmailCommand(signBytes)),
		EmailHash:         stored.EmailSalt,
		Proof:             cred.ProofJSON(),
		PublicInputs:      cred.PublicInputs,
		AllowedEmailHosts: stored.AllowedEmailHosts,
	})
	if err != nil || res == nil || !res.Verified {
		return authenticator.OutcomeReject, authenticator.ReasonZKEmailRejected
	}
	return authenticator.OutcomeAccept, authenticator.ReasonOK
}
