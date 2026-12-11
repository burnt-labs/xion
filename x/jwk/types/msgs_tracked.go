package types

import (
	"fmt"

	errorsmod "cosmossdk.io/errors"

	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
)

var (
	_ sdk.HasValidateBasic = &MsgSetTrustedIssuer{}
	_ sdk.HasValidateBasic = &MsgRemoveTrustedIssuer{}
	_ sdk.HasValidateBasic = &MsgSetIssuerPinned{}
	_ sdk.HasValidateBasic = &MsgSetAudienceIssuer{}
)

func validateAuthority(authority string) error {
	if _, err := sdk.AccAddressFromBech32(authority); err != nil {
		return fmt.Errorf("invalid authority address: %w", err)
	}
	return nil
}

// ValidateBasic checks the authority address and the issuer.
func (m *MsgSetTrustedIssuer) ValidateBasic() error {
	if err := validateAuthority(m.Authority); err != nil {
		return err
	}
	return ValidateTrustedIssuer(TrustedIssuer{Id: m.Id, JwksUri: m.JwksUri, Iss: m.Iss})
}

// ValidateBasic checks the authority address and the issuer id.
func (m *MsgRemoveTrustedIssuer) ValidateBasic() error {
	if err := validateAuthority(m.Authority); err != nil {
		return err
	}
	return ValidateIssuerID(m.Id)
}

// ValidateBasic checks the authority address and the issuer id.
func (m *MsgSetIssuerPinned) ValidateBasic() error {
	if err := validateAuthority(m.Authority); err != nil {
		return err
	}
	return ValidateIssuerID(m.Id)
}

// ValidateBasic checks the authority address, the audience, the issuer id
// when binding and the key length. Binding rules need state and are checked
// by the message server.
func (m *MsgSetAudienceIssuer) ValidateBasic() error {
	if err := validateAuthority(m.Authority); err != nil {
		return err
	}
	if m.Aud == "" {
		return errorsmod.Wrap(sdkerrors.ErrInvalidRequest, "audience must not be empty")
	}
	if m.IssuerId != "" {
		if err := ValidateIssuerID(m.IssuerId); err != nil {
			return err
		}
	}
	if len(m.Key) > MaxJWKKeySize {
		return errorsmod.Wrapf(ErrInvalidJWK, "key size %d exceeds maximum %d bytes", len(m.Key), MaxJWKKeySize)
	}
	return nil
}
