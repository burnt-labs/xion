package types

import (
	"encoding/binary"
	"errors"
	"fmt"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

// NewGenesisState returns a genesis state with the default classical policy
// (allowed for both account classes) and no guardians.
func NewGenesisState(nextAccountID uint64, params *Params) *GenesisState {
	policy := DefaultClassicalPolicy()
	guardians := EmptyGuardianSet()
	return &GenesisState{
		NextAccountId:   nextAccountID,
		Params:          params,
		ClassicalPolicy: &policy,
		GuardianSet:     &guardians,
	}
}

func DefaultGenesisState() *GenesisState {
	return NewGenesisState(1, DefaultParams())
}

func (gs *GenesisState) Validate() error {
	if gs.Params == nil {
		return errors.New("params cannot be nil")
	}
	if err := gs.Params.Validate(); err != nil {
		return err
	}
	if len(gs.AccountAddresses) > 0 && !gs.Params.RegistrationConfigured() {
		return errors.New("account address registry requires configured address derivation")
	}
	if err := validateAccountAddresses(gs.AccountAddresses); err != nil {
		return err
	}
	if err := gs.validateClassical(); err != nil {
		return err
	}
	return validateGenesisAccountKeys(gs.AccountKeys)
}

func validateGenesisAccountKeys(entries []AccountKeys) error {
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if err := entry.Validate(); err != nil {
			return err
		}
		if _, dup := seen[entry.Address]; dup {
			return ErrInvalidAccountKeys.Wrapf("duplicate genesis entry for %s", entry.Address)
		}
		seen[entry.Address] = struct{}{}
	}
	return nil
}

// validateClassical checks the classical policy, the guardian set and the
// pending approvals. An unset policy or guardian set is valid and stands for
// the default: genesis files written before these fields existed still load.
func (gs *GenesisState) validateClassical() error {
	if gs.ClassicalPolicy != nil {
		if err := gs.ClassicalPolicy.Validate(); err != nil {
			return err
		}
	}
	guardians := EmptyGuardianSet()
	if gs.GuardianSet != nil {
		guardians = *gs.GuardianSet
	}
	if err := guardians.Validate(); err != nil {
		return err
	}
	seen := make(map[string]struct{}, len(gs.GuardianApprovals))
	for _, approval := range gs.GuardianApprovals {
		if err := approval.Validate(); err != nil {
			return err
		}
		if !guardians.Contains(approval.Guardian) {
			return ErrNotGuardian.Wrapf("genesis approval from %s", approval.Guardian)
		}
		if _, dup := seen[approval.Guardian]; dup {
			return ErrInvalidGuardianSet.Wrapf("duplicate genesis approval from %s", approval.Guardian)
		}
		seen[approval.Guardian] = struct{}{}
	}
	return nil
}

func validateAccountAddresses(entries []*AccountAddress) error {
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if entry == nil {
			return errors.New("account address registry entry cannot be nil")
		}
		sender, err := sdk.AccAddressFromBech32(entry.Sender)
		if err != nil {
			return fmt.Errorf("invalid account address registry sender: %w", err)
		}
		if _, err := sdk.AccAddressFromBech32(entry.Address); err != nil {
			return fmt.Errorf("invalid account address registry address: %w", err)
		}
		if err := wasmtypes.ValidateSalt(entry.Salt); err != nil {
			return fmt.Errorf("invalid account address registry salt: %w", err)
		}

		keyBytes := make([]byte, 8+len(sender)+len(entry.Salt))
		binary.BigEndian.PutUint64(keyBytes[:8], uint64(len(sender)))
		copy(keyBytes[8:], sender)
		copy(keyBytes[8+len(sender):], entry.Salt)
		key := string(keyBytes)
		if _, ok := seen[key]; ok {
			return errors.New("duplicate account address registry entry")
		}
		seen[key] = struct{}{}
	}

	return nil
}
