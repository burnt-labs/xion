package types

import (
	"crypto/sha256"
	"fmt"

	"github.com/lestrrat-go/jwx/v2/jwa"
	"github.com/lestrrat-go/jwx/v2/jwk"

	errorsmod "cosmossdk.io/errors"

	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
)

// DefaultIndex is the default global index
const DefaultIndex uint64 = 1

// DefaultGenesis returns the default genesis state
func DefaultGenesis() *GenesisState {
	return &GenesisState{
		AudienceList:        []Audience{},
		AudienceClaimList:   []AudienceClaimEntry{},
		RetiredAudienceList: []AudienceClaimEntry{},
		TrustedIssuers:      []TrustedIssuer{},
		TrackedJwks:         []TrackedJWKS{},
		// this line is used by starport scaffolding # genesis/types/default
		Params: DefaultParams(),
	}
}

// Validate performs basic genesis state validation returning an error upon any
// failure.
func (gs GenesisState) Validate() error {
	issuers, err := gs.validateTrustedIssuers()
	if err != nil {
		return err
	}

	// Check for duplicated index in audience
	audienceIndexMap := make(map[string]struct{})

	for _, elem := range gs.AudienceList {
		_, err := sdk.AccAddressFromBech32(elem.Admin)
		if err != nil {
			return errorsmod.Wrapf(sdkerrors.ErrInvalidAddress, "invalid admin address (%s)", err)
		}

		index := string(AudienceKey(elem.Aud))
		if _, ok := audienceIndexMap[index]; ok {
			return fmt.Errorf("duplicated index for audience")
		}
		audienceIndexMap[index] = struct{}{}

		if elem.IssuerId != "" {
			if _, ok := issuers[elem.IssuerId]; !ok {
				return errorsmod.Wrapf(sdkerrors.ErrInvalidRequest, "audience %s is bound to unknown trusted issuer %s", elem.Aud, elem.IssuerId)
			}
		}

		// Validate JWK key format if key is present
		if elem.Key != "" {
			// Enforce size limit before parsing to avoid expensive operations on huge inputs.
			if len(elem.Key) > MaxJWKKeySize {
				return errorsmod.Wrapf(ErrInvalidJWK, "key size %d exceeds maximum %d bytes for audience %s", len(elem.Key), MaxJWKKeySize, elem.Aud)
			}

			// AKP (ML-DSA) keys and key sets; single RSA/EC/OKP keys keep the checks below.
			if !IsLegacyAudienceKey(elem.Key) {
				if _, err := ParseAudienceKeys(elem.Key); err != nil {
					return errorsmod.Wrapf(err, "invalid JWK in genesis for audience %s", elem.Aud)
				}
				continue
			}

			parsedKey, err := jwk.ParseKey([]byte(elem.Key))
			if err != nil {
				return errorsmod.Wrapf(ErrInvalidJWK, "invalid JWK in genesis for audience %s: %s", elem.Aud, err)
			}

			// Reject symmetric (HMAC) and "none" signature algorithms — these are
			// disallowed for the same reasons as in MsgCreateAudience/MsgUpdateAudience.
			var sigAlg jwa.SignatureAlgorithm
			if err := sigAlg.Accept(parsedKey.Algorithm().String()); err != nil {
				return errorsmod.Wrapf(ErrInvalidJWK, "invalid algorithm in genesis JWK for audience %s: %s", elem.Aud, err)
			}

			switch sigAlg {
			case jwa.HS256, jwa.HS384, jwa.HS512, jwa.NoSignature:
				return errorsmod.Wrapf(ErrInvalidJWK, "invalid algorithm %s in genesis JWK for audience %s", sigAlg.String(), elem.Aud)
			}

			if err := ValidateJWKKeySize(parsedKey); err != nil {
				return errorsmod.Wrapf(ErrInvalidJWK, "invalid key material in genesis JWK for audience %s: %s", elem.Aud, err)
			}

			if err := validateJWKKeyTypeAlgConsistency(parsedKey, sigAlg); err != nil {
				return errorsmod.Wrapf(ErrInvalidJWK, "key type/algorithm mismatch in genesis JWK for audience %s: %s", elem.Aud, err)
			}
		}
	}
	if err := validateAudienceClaimEntries("audience claim", gs.AudienceClaimList); err != nil {
		return err
	}
	if err := validateAudienceClaimEntries("retired audience", gs.RetiredAudienceList); err != nil {
		return err
	}
	// this line is used by starport scaffolding # genesis/types/validate

	return gs.Params.Validate()
}

// validateTrustedIssuers checks the trusted issuers and tracked key sets and
// returns the set of issuer ids.
func (gs GenesisState) validateTrustedIssuers() (map[string]struct{}, error) {
	if len(gs.TrustedIssuers) > MaxTrustedIssuers {
		return nil, errorsmod.Wrapf(sdkerrors.ErrInvalidRequest, "at most %d trusted issuers, got %d", MaxTrustedIssuers, len(gs.TrustedIssuers))
	}
	issuers := make(map[string]struct{}, len(gs.TrustedIssuers))
	for _, ti := range gs.TrustedIssuers {
		if err := ValidateTrustedIssuer(ti); err != nil {
			return nil, err
		}
		if _, ok := issuers[ti.Id]; ok {
			return nil, errorsmod.Wrapf(sdkerrors.ErrInvalidRequest, "duplicate trusted issuer %s", ti.Id)
		}
		issuers[ti.Id] = struct{}{}
	}
	tracked := make(map[string]struct{}, len(gs.TrackedJwks))
	for _, t := range gs.TrackedJwks {
		if _, ok := issuers[t.IssuerId]; !ok {
			return nil, errorsmod.Wrapf(sdkerrors.ErrInvalidRequest, "tracked key set for unknown trusted issuer %s", t.IssuerId)
		}
		if _, ok := tracked[t.IssuerId]; ok {
			return nil, errorsmod.Wrapf(sdkerrors.ErrInvalidRequest, "duplicate tracked key set for %s", t.IssuerId)
		}
		tracked[t.IssuerId] = struct{}{}
	}
	return issuers, nil
}

// validateAudienceClaimEntries checks that every entry has a SHA-256 hash and a
// valid signer address, and that no hash appears twice.
func validateAudienceClaimEntries(kind string, entries []AudienceClaimEntry) error {
	seen := make(map[string]struct{}, len(entries))
	for _, elem := range entries {
		if len(elem.AudHash) != sha256.Size {
			return fmt.Errorf("%s hash is %d bytes; expected %d", kind, len(elem.AudHash), sha256.Size)
		}
		if _, err := sdk.AccAddressFromBech32(elem.Signer); err != nil {
			return errorsmod.Wrapf(sdkerrors.ErrInvalidAddress, "invalid %s signer address (%s)", kind, err)
		}
		key := string(elem.AudHash)
		if _, ok := seen[key]; ok {
			return fmt.Errorf("duplicated %s hash %x", kind, elem.AudHash)
		}
		seen[key] = struct{}{}
	}
	return nil
}
