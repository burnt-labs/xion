package types

import "cosmossdk.io/errors"

var (
	ErrMalformedAllowList            = errors.Register(ModuleName, 2, "code ID allow list must contain non-zero, unique, and sorted code IDs")
	ErrNonEmptyAllowList             = errors.Register(ModuleName, 3, "code ID allow list must be empty when AllowAllCodeIDs is true")
	ErrNotAllowedCodeID              = errors.Register(ModuleName, 4, "not an allowed wasm code ID")
	ErrNotBaseAccount                = errors.Register(ModuleName, 5, "account is not an authtypes.BaseAccount")
	ErrNotSingleSignature            = errors.Register(ModuleName, 6, "signature is not a txsigning.SingleSignatureData")
	ErrParsingParams                 = errors.Register(ModuleName, 7, "failed to marshal or unmarshal module params")
	ErrZeroMaxGas                    = errors.Register(ModuleName, 8, "max gas cannot be zero")
	ErrNoBlockTime                   = errors.Register(ModuleName, 9, "block time can not be zero")
	ErrRegistrationDisabled          = errors.Register(ModuleName, 10, "abstract account registration is disabled")
	ErrImmutableAddressHash          = errors.Register(ModuleName, 12, "address derivation hash is immutable once configured")
	ErrCodeIDNotFound                = errors.Register(ModuleName, 13, "wasm code ID does not exist")
	ErrAccountAlreadyRegistered      = errors.Register(ModuleName, 14, "account namespace is already registered")
	ErrRegistrationNotConfigured     = errors.Register(ModuleName, 16, "abstract account address derivation hash is not configured")
	ErrInvalidAddressDerivationHash  = errors.Register(ModuleName, 17, "address derivation hash must be exactly 32 bytes")
	ErrInvalidAccountAddressRegistry = errors.Register(ModuleName, 18, "invalid account address registry entry")

	// Codes 19-29 are reserved for native authenticator verification.
	ErrNativeVerifierConfig       = errors.Register(ModuleName, 19, "invalid native verifier configuration")
	ErrAuthenticatorState         = errors.Register(ModuleName, 20, "invalid account contract authenticator state")
	ErrIndexUnavailable           = errors.Register(ModuleName, 21, "authenticator index sweep is unavailable")
	ErrInvalidAuthenticatorLookup = errors.Register(ModuleName, 22, "invalid authenticator lookup")

	// Codes 30-39 are reserved for the classical signature policy.
	ErrClassicalSignatureRejected = errors.Register(ModuleName, 30, "classical signature rejected by the chain's signature policy")
	ErrInvalidClassicalPolicy     = errors.Register(ModuleName, 31, "invalid classical signature policy")
	ErrClassicalModeUnavailable   = errors.Register(ModuleName, 32, "classical mode is not available in this release")
	ErrInvalidGuardianSet         = errors.Register(ModuleName, 33, "invalid guardian set")
	ErrNotGuardian                = errors.Register(ModuleName, 34, "signer is not a guardian")
	ErrGuardianKeyNotPostQuantum  = errors.Register(ModuleName, 35, "guardian account must hold an ML-DSA-65 public key")
	ErrPolicyNotTighter           = errors.Register(ModuleName, 36, "guardians can only tighten the classical policy")
	ErrGuardianNotTxSigner        = errors.Register(ModuleName, 37, "guardian approval must be signed by the guardian's own key in the transaction")

	// Codes 40-49 are reserved for registered account keys.
	ErrInvalidAccountKeys       = errors.Register(ModuleName, 40, "invalid account keys")
	ErrAccountKeysNotAllowed    = errors.Register(ModuleName, 41, "account cannot register keys")
	ErrAccountKeysNotTxSigner   = errors.Register(ModuleName, 42, "account keys can only be set by a message in a transaction the account itself signs")
	ErrAccountKeysNotSignedWith = errors.Register(ModuleName, 43, "registered account keys can only be replaced in a transaction signed with them")
	ErrAccountKeyProof          = errors.Register(ModuleName, 44, "a key's proof does not verify")
)
