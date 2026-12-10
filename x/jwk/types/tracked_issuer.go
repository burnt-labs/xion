package types

import (
	"net/url"
	"regexp"
	"strings"

	errorsmod "cosmossdk.io/errors"

	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
)

var issuerIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// ValidateIssuerID checks a trusted issuer id against ^[a-z0-9][a-z0-9-]{0,63}$.
func ValidateIssuerID(id string) error {
	if !issuerIDPattern.MatchString(id) {
		return errorsmod.Wrapf(sdkerrors.ErrInvalidRequest, "issuer id %q must match %s", id, issuerIDPattern.String())
	}
	return nil
}

// ValidateTrustedIssuer checks a trusted issuer's id, jwks_uri and iss.
func ValidateTrustedIssuer(ti TrustedIssuer) error {
	if err := ValidateIssuerID(ti.Id); err != nil {
		return err
	}
	if err := validateJWKSURI(ti.JwksUri); err != nil {
		return err
	}
	if len(ti.Iss) > MaxTrustedIssuerURI {
		return errorsmod.Wrapf(sdkerrors.ErrInvalidRequest, "iss length %d exceeds %d bytes", len(ti.Iss), MaxTrustedIssuerURI)
	}
	return nil
}

func validateJWKSURI(raw string) error {
	if len(raw) > MaxTrustedIssuerURI {
		return errorsmod.Wrapf(sdkerrors.ErrInvalidRequest, "jwks_uri length %d exceeds %d bytes", len(raw), MaxTrustedIssuerURI)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errorsmod.Wrapf(sdkerrors.ErrInvalidRequest, "invalid jwks_uri: %s", err)
	}
	if u.Scheme != "https" {
		return errorsmod.Wrap(sdkerrors.ErrInvalidRequest, "jwks_uri must use https")
	}
	if u.Host == "" || u.Hostname() == "" {
		return errorsmod.Wrap(sdkerrors.ErrInvalidRequest, "jwks_uri must have a host")
	}
	if u.User != nil {
		return errorsmod.Wrap(sdkerrors.ErrInvalidRequest, "jwks_uri must not contain userinfo")
	}
	if u.Fragment != "" || strings.Contains(raw, "#") {
		return errorsmod.Wrap(sdkerrors.ErrInvalidRequest, "jwks_uri must not contain a fragment")
	}
	return nil
}
