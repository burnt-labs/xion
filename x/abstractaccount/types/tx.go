package types

import (
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
)

var (
	_ sdk.Msg = &MsgUpdateParams{}
	_ sdk.Msg = &MsgRegisterAccount{}
	_ sdk.Msg = &MsgSetClassicalPolicy{}
	_ sdk.Msg = &MsgUpdateGuardianSet{}
	_ sdk.Msg = &MsgGuardianApprove{}
)

// ------------------------------- UpdateParams --------------------------------

func (m *MsgUpdateParams) ValidateBasic() error {
	if _, err := sdk.AccAddressFromBech32(m.Sender); err != nil {
		return sdkerrors.ErrInvalidRequest.Wrap("invalid sender address")
	}
	// Params is a pointer field; a tx that omits it decodes to nil, and
	// ValidateBasic runs before any authority check, so this must not panic.
	if m.Params == nil {
		return sdkerrors.ErrInvalidRequest.Wrap("params cannot be nil")
	}
	return m.Params.Validate()
}

func (m *MsgUpdateParams) GetSigners() []sdk.AccAddress {
	// We've already asserted the sender address is valid in ValidateBasic, so we
	// can safely ignore the error here.
	senderAddr, _ := sdk.AccAddressFromBech32(m.Sender)

	return []sdk.AccAddress{senderAddr}
}

// ------------------------------ RegisterAccount ------------------------------

func (m *MsgRegisterAccount) ValidateBasic() error {
	if _, err := sdk.AccAddressFromBech32(m.Sender); err != nil {
		return sdkerrors.ErrInvalidRequest.Wrap("invalid sender address")
	}
	if m.CodeID == 0 {
		return sdkerrors.ErrInvalidRequest.Wrap("code id cannot be zero")
	}

	if err := m.Msg.ValidateBasic(); err != nil {
		return sdkerrors.ErrInvalidRequest.Wrapf("invalid init msg: %s", err.Error())
	}

	if !m.Funds.IsValid() {
		return sdkerrors.ErrInvalidCoins
	}

	return wasmtypes.ValidateSalt(m.Salt)
}

func (m *MsgRegisterAccount) GetSigners() []sdk.AccAddress {
	senderAddr, _ := sdk.AccAddressFromBech32(m.Sender)

	return []sdk.AccAddress{senderAddr}
}

// ---------------------------- SetClassicalPolicy -----------------------------

func (m *MsgSetClassicalPolicy) ValidateBasic() error {
	if _, err := sdk.AccAddressFromBech32(m.Authority); err != nil {
		return sdkerrors.ErrInvalidRequest.Wrap("invalid authority address")
	}
	return m.Policy.Validate()
}

func (m *MsgSetClassicalPolicy) GetSigners() []sdk.AccAddress {
	addr, _ := sdk.AccAddressFromBech32(m.Authority)

	return []sdk.AccAddress{addr}
}

// ---------------------------- UpdateGuardianSet -----------------------------

func (m *MsgUpdateGuardianSet) ValidateBasic() error {
	if _, err := sdk.AccAddressFromBech32(m.Authority); err != nil {
		return sdkerrors.ErrInvalidRequest.Wrap("invalid authority address")
	}
	return m.GuardianSet.Validate()
}

func (m *MsgUpdateGuardianSet) GetSigners() []sdk.AccAddress {
	addr, _ := sdk.AccAddressFromBech32(m.Authority)

	return []sdk.AccAddress{addr}
}

// ----------------------------- GuardianApprove ------------------------------

func (m *MsgGuardianApprove) ValidateBasic() error {
	if _, err := sdk.AccAddressFromBech32(m.Guardian); err != nil {
		return sdkerrors.ErrInvalidRequest.Wrap("invalid guardian address")
	}
	return m.Target.Validate()
}

func (m *MsgGuardianApprove) GetSigners() []sdk.AccAddress {
	addr, _ := sdk.AccAddressFromBech32(m.Guardian)

	return []sdk.AccAddress{addr}
}
