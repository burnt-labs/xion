package types

import (
	"time"

	errorsmod "cosmossdk.io/errors"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

// MaxGuardians is the largest guardian set governance can install.
const MaxGuardians = 16

// MaxGuardianApprovalTTL is the longest a guardian approval may count.
const MaxGuardianApprovalTTL = 7 * 24 * time.Hour

// Event sources for EventClassicalPolicyChanged.
const (
	ClassicalPolicySourceGovernance = "governance"
	ClassicalPolicySourceGuardians  = "guardians"
)

// DefaultClassicalPolicy allows classical signatures for both account classes.
func DefaultClassicalPolicy() ClassicalPolicy {
	return ClassicalPolicy{
		SmartAccounts: CLASSICAL_MODE_ALLOWED,
		BaseAccounts:  CLASSICAL_MODE_ALLOWED,
	}
}

// ValidateClassicalMode accepts the modes that can be stored in this release:
// ALLOWED and FROZEN. ENROLL_ONLY exists in the enum but cannot be set until
// classical signatures can enroll a post-quantum key.
func ValidateClassicalMode(m ClassicalMode) error {
	switch m {
	case CLASSICAL_MODE_ALLOWED, CLASSICAL_MODE_FROZEN:
		return nil
	case CLASSICAL_MODE_ENROLL_ONLY:
		return ErrClassicalModeUnavailable.Wrapf("%s", m)
	default:
		return ErrInvalidClassicalPolicy.Wrapf("unknown classical mode %d", int32(m))
	}
}

// Validate checks both account classes.
func (p ClassicalPolicy) Validate() error {
	if err := ValidateClassicalMode(p.SmartAccounts); err != nil {
		return errorsmod.Wrap(err, "smart accounts")
	}
	if err := ValidateClassicalMode(p.BaseAccounts); err != nil {
		return errorsmod.Wrap(err, "base accounts")
	}
	return nil
}

// AllAllowed reports whether both account classes accept classical signatures.
func (p ClassicalPolicy) AllAllowed() bool {
	return p.SmartAccounts == CLASSICAL_MODE_ALLOWED && p.BaseAccounts == CLASSICAL_MODE_ALLOWED
}

// TightensOrEqual reports whether p is at least as strict as cur in both
// account classes.
func (p ClassicalPolicy) TightensOrEqual(cur ClassicalPolicy) bool {
	return p.SmartAccounts >= cur.SmartAccounts && p.BaseAccounts >= cur.BaseAccounts
}

// StrictlyTightens reports whether p is at least as strict as cur in both
// account classes and stricter in at least one.
func (p ClassicalPolicy) StrictlyTightens(cur ClassicalPolicy) bool {
	return p.TightensOrEqual(cur) && p != cur
}

// EmptyGuardianSet has no guardians, a zero threshold and a zero TTL.
func EmptyGuardianSet() GuardianSet {
	return GuardianSet{}
}

// IsEmpty reports whether the set has no guardians.
func (g GuardianSet) IsEmpty() bool {
	return len(g.Guardians) == 0
}

// Validate checks the guardian set. An empty set must have a zero threshold
// and TTL. A non-empty set holds 1..MaxGuardians valid, strictly ascending
// (sorted and unique) bech32 addresses, a threshold between 1 and the number of
// guardians, and a TTL in (0, MaxGuardianApprovalTTL].
func (g GuardianSet) Validate() error {
	if g.IsEmpty() {
		if g.Threshold != 0 || g.ApprovalTtl != 0 {
			return ErrInvalidGuardianSet.Wrap("an empty guardian set must have a zero threshold and approval ttl")
		}
		return nil
	}
	if len(g.Guardians) > MaxGuardians {
		return ErrInvalidGuardianSet.Wrapf("at most %d guardians, got %d", MaxGuardians, len(g.Guardians))
	}
	if g.Threshold == 0 || int(g.Threshold) > len(g.Guardians) {
		return ErrInvalidGuardianSet.Wrapf("threshold must be between 1 and %d, got %d", len(g.Guardians), g.Threshold)
	}
	if g.ApprovalTtl <= 0 || g.ApprovalTtl > MaxGuardianApprovalTTL {
		return ErrInvalidGuardianSet.Wrapf("approval ttl must be in (0, %s], got %s", MaxGuardianApprovalTTL, g.ApprovalTtl)
	}
	for i, guardian := range g.Guardians {
		addr, err := sdk.AccAddressFromBech32(guardian)
		if err != nil {
			return ErrInvalidGuardianSet.Wrapf("guardian %d: %s", i, err)
		}
		if addr.String() != guardian {
			return ErrInvalidGuardianSet.Wrapf("guardian %d: address is not in canonical form", i)
		}
		if i > 0 && g.Guardians[i-1] >= guardian {
			return ErrInvalidGuardianSet.Wrap("guardians must be unique and sorted ascending")
		}
	}
	return nil
}

// Contains reports whether addr is a guardian.
func (g GuardianSet) Contains(addr string) bool {
	for _, guardian := range g.Guardians {
		if guardian == addr {
			return true
		}
	}
	return false
}

// Validate checks an approval on its own: a valid guardian address and a
// valid target.
func (a GuardianApproval) Validate() error {
	if _, err := sdk.AccAddressFromBech32(a.Guardian); err != nil {
		return ErrInvalidGuardianSet.Wrapf("approval guardian: %s", err)
	}
	return a.Target.Validate()
}
