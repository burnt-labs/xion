package authenticator

import (
	"strings"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// Outcome is the result of native verification.
type Outcome uint8

const (
	OutcomeAccept Outcome = iota + 1
	OutcomeReject
	OutcomeUnsupported // not compared
)

// Reason names why native verification reached its outcome. The values are
// stable labels for metrics and logs.
type Reason string

const (
	ReasonOK                       Reason = "ok"
	ReasonEmptyCredential          Reason = "empty_credential" //nolint:gosec // G101: a metric label, not a credential
	ReasonShortCredential          Reason = "short_credential" //nolint:gosec // G101: a metric label, not a credential
	ReasonUnknownAuthenticatorID   Reason = "unknown_authenticator_id"
	ReasonUnparseableAuthenticator Reason = "unparseable_authenticator"
	ReasonSignatureLength          Reason = "signature_length"
	ReasonBadPubKey                Reason = "bad_pubkey"
	ReasonBadSignature             Reason = "bad_signature"
	ReasonEthAddress               Reason = "eth_address"
	ReasonEthRecovery              Reason = "eth_recovery"
	ReasonJWTNotUTF8               Reason = "jwt_not_utf8"
	ReasonJWTRejected              Reason = "jwt_rejected"
	ReasonJWTPayload               Reason = "jwt_payload"
	ReasonJWTTxHash                Reason = "jwt_tx_hash"
	ReasonPasskeyRejected          Reason = "passkey_rejected"
	ReasonZKEmailRejected          Reason = "zkemail_rejected"
	ReasonMLDSARejected            Reason = "mldsa_rejected"
	ReasonHardeningSignMode        Reason = "hardening_sign_mode"
	ReasonHardeningZKProof         Reason = "hardening_zk_noncanonical"
	ReasonUnsupportedKind          Reason = "unsupported_kind"
	ReasonUnknownCode              Reason = "unknown_code"
)

// hardeningPrefix marks reasons for rules that native verification applies on
// top of what the deployed contract checks.
const hardeningPrefix = "hardening_"

// IsHardening reports whether r comes from a native-only rule rather than
// from mirroring the contract.
func (r Reason) IsHardening() bool {
	return strings.HasPrefix(string(r), hardeningPrefix)
}

// Verdict is the native result for one credential.
type Verdict struct {
	Outcome         Outcome
	Reason          Reason
	Kind            types.AuthenticatorKind // AuthenticatorUnknown when the envelope rejected before lookup
	AuthenticatorID uint8
	Gas             uint64 // the kind's native schedule for this input; 0 when not reached
}
