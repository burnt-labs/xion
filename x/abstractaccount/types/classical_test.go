package types_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

const (
	allowed    = types.CLASSICAL_MODE_ALLOWED
	enrollOnly = types.CLASSICAL_MODE_ENROLL_ONLY
	frozen     = types.CLASSICAL_MODE_FROZEN
)

func policy(smart, base types.ClassicalMode) types.ClassicalPolicy {
	return types.ClassicalPolicy{SmartAccounts: smart, BaseAccounts: base}
}

// sortedAddrs returns n distinct bech32 addresses in ascending string order.
func sortedAddrs(n int) []string {
	addrs := make([]string, n)
	for i := range addrs {
		addrs[i] = sdk.AccAddress([]byte(strings.Repeat(string(rune('a'+i)), 20))).String()
	}
	for i := 1; i < len(addrs); i++ {
		for j := i; j > 0 && addrs[j-1] > addrs[j]; j-- {
			addrs[j-1], addrs[j] = addrs[j], addrs[j-1]
		}
	}
	return addrs
}

func TestValidateClassicalMode(t *testing.T) {
	require.NoError(t, types.ValidateClassicalMode(allowed))
	require.NoError(t, types.ValidateClassicalMode(frozen))
	require.ErrorIs(t, types.ValidateClassicalMode(enrollOnly), types.ErrClassicalModeUnavailable)
	require.ErrorIs(t, types.ValidateClassicalMode(types.CLASSICAL_MODE_UNSPECIFIED), types.ErrInvalidClassicalPolicy)
	require.ErrorIs(t, types.ValidateClassicalMode(types.ClassicalMode(9)), types.ErrInvalidClassicalPolicy)
}

func TestClassicalPolicyValidate(t *testing.T) {
	require.NoError(t, types.DefaultClassicalPolicy().Validate())
	require.NoError(t, policy(frozen, frozen).Validate())
	require.ErrorIs(t, policy(enrollOnly, allowed).Validate(), types.ErrClassicalModeUnavailable)
	require.ErrorIs(t, policy(allowed, types.CLASSICAL_MODE_UNSPECIFIED).Validate(), types.ErrInvalidClassicalPolicy)
}

func TestClassicalPolicyDefaultAndAllAllowed(t *testing.T) {
	require.Equal(t, policy(allowed, allowed), types.DefaultClassicalPolicy())
	require.True(t, types.DefaultClassicalPolicy().AllAllowed())
	require.False(t, policy(frozen, allowed).AllAllowed())
	require.False(t, policy(allowed, frozen).AllAllowed())
}

func TestClassicalPolicyStrictlyTightens(t *testing.T) {
	cases := []struct {
		name      string
		target    types.ClassicalPolicy
		current   types.ClassicalPolicy
		tightens  bool
		orEqualTo bool
	}{
		{"freeze smart over allowed", policy(frozen, allowed), policy(allowed, allowed), true, true},
		{"same policy", policy(allowed, allowed), policy(allowed, allowed), false, true},
		{"tightens smart but loosens base", policy(frozen, allowed), policy(allowed, frozen), false, false},
		{"freeze base on top of smart", policy(frozen, frozen), policy(frozen, allowed), true, true},
		{"loosen both", policy(allowed, allowed), policy(frozen, frozen), false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.tightens, tc.target.StrictlyTightens(tc.current))
			require.Equal(t, tc.orEqualTo, tc.target.TightensOrEqual(tc.current))
		})
	}
}

func TestGuardianSetValidate(t *testing.T) {
	addrs := sortedAddrs(17)
	a, b, c := addrs[0], addrs[1], addrs[2]

	cases := []struct {
		name string
		set  types.GuardianSet
		ok   bool
	}{
		{"empty", types.EmptyGuardianSet(), true},
		{"2 of 3", types.GuardianSet{Guardians: []string{a, b, c}, Threshold: 2, ApprovalTtl: 24 * time.Hour}, true},
		{"16 guardians", types.GuardianSet{Guardians: addrs[:16], Threshold: 9, ApprovalTtl: time.Hour}, true},
		{"ttl at the maximum", types.GuardianSet{Guardians: []string{a}, Threshold: 1, ApprovalTtl: types.MaxGuardianApprovalTTL}, true},
		{"threshold 0 with members", types.GuardianSet{Guardians: []string{a, b, c}, Threshold: 0, ApprovalTtl: time.Hour}, false},
		{"threshold 4 of 3", types.GuardianSet{Guardians: []string{a, b, c}, Threshold: 4, ApprovalTtl: time.Hour}, false},
		{"17 guardians", types.GuardianSet{Guardians: addrs, Threshold: 9, ApprovalTtl: time.Hour}, false},
		{"unsorted", types.GuardianSet{Guardians: []string{b, a}, Threshold: 1, ApprovalTtl: time.Hour}, false},
		{"duplicate", types.GuardianSet{Guardians: []string{a, a}, Threshold: 1, ApprovalTtl: time.Hour}, false},
		{"invalid address", types.GuardianSet{Guardians: []string{"not-an-address"}, Threshold: 1, ApprovalTtl: time.Hour}, false},
		{"ttl 0 with members", types.GuardianSet{Guardians: []string{a}, Threshold: 1}, false},
		{"negative ttl", types.GuardianSet{Guardians: []string{a}, Threshold: 1, ApprovalTtl: -time.Hour}, false},
		{"ttl 8 days", types.GuardianSet{Guardians: []string{a}, Threshold: 1, ApprovalTtl: 8 * 24 * time.Hour}, false},
		{"empty with threshold 1", types.GuardianSet{Threshold: 1}, false},
		{"empty with a ttl", types.GuardianSet{ApprovalTtl: time.Hour}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.set.Validate()
			if tc.ok {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, types.ErrInvalidGuardianSet)
		})
	}

	set := types.GuardianSet{Guardians: []string{a, b}, Threshold: 1, ApprovalTtl: time.Hour}
	require.True(t, set.Contains(a))
	require.False(t, set.Contains(c))
}

func TestClassicalMsgValidateBasic(t *testing.T) {
	addr := sortedAddrs(1)[0]

	require.NoError(t, (&types.MsgGuardianApprove{Guardian: addr, Target: policy(frozen, frozen)}).ValidateBasic())
	require.ErrorIs(t, (&types.MsgGuardianApprove{Guardian: addr, Target: policy(enrollOnly, frozen)}).ValidateBasic(), types.ErrClassicalModeUnavailable)
	require.Error(t, (&types.MsgGuardianApprove{Guardian: "bad", Target: policy(frozen, frozen)}).ValidateBasic())

	require.NoError(t, (&types.MsgSetClassicalPolicy{Authority: addr, Policy: policy(allowed, allowed)}).ValidateBasic())
	require.ErrorIs(t, (&types.MsgSetClassicalPolicy{Authority: addr, Policy: policy(allowed, enrollOnly)}).ValidateBasic(), types.ErrClassicalModeUnavailable)
	require.ErrorIs(t, (&types.MsgSetClassicalPolicy{Authority: addr}).ValidateBasic(), types.ErrInvalidClassicalPolicy)
	require.Error(t, (&types.MsgSetClassicalPolicy{Authority: "bad", Policy: policy(allowed, allowed)}).ValidateBasic())

	require.NoError(t, (&types.MsgUpdateGuardianSet{Authority: addr, GuardianSet: types.EmptyGuardianSet()}).ValidateBasic())
	require.ErrorIs(t, (&types.MsgUpdateGuardianSet{Authority: addr, GuardianSet: types.GuardianSet{Threshold: 1}}).ValidateBasic(), types.ErrInvalidGuardianSet)
	require.Error(t, (&types.MsgUpdateGuardianSet{Authority: "bad"}).ValidateBasic())

	signer := sdk.MustAccAddressFromBech32(addr)
	require.Equal(t, []sdk.AccAddress{signer}, (&types.MsgGuardianApprove{Guardian: addr}).GetSigners())
	require.Equal(t, []sdk.AccAddress{signer}, (&types.MsgSetClassicalPolicy{Authority: addr}).GetSigners())
	require.Equal(t, []sdk.AccAddress{signer}, (&types.MsgUpdateGuardianSet{Authority: addr}).GetSigners())
}

func TestGenesisValidateClassical(t *testing.T) {
	addrs := sortedAddrs(4)
	set := types.GuardianSet{Guardians: addrs[:3], Threshold: 2, ApprovalTtl: time.Hour}
	approval := func(guardian string) types.GuardianApproval {
		return types.GuardianApproval{Guardian: guardian, Target: policy(frozen, frozen), SubmittedAt: time.Unix(1, 0).UTC()}
	}
	withClassical := func(p *types.ClassicalPolicy, g *types.GuardianSet, approvals ...types.GuardianApproval) *types.GenesisState {
		gs := types.NewGenesisState(1, types.DefaultParams())
		gs.ClassicalPolicy = p
		gs.GuardianSet = g
		gs.GuardianApprovals = approvals
		return gs
	}
	frozenBoth := policy(frozen, frozen)
	enroll := policy(enrollOnly, allowed)
	badSet := types.GuardianSet{Threshold: 1}

	require.NoError(t, types.DefaultGenesisState().Validate())
	require.Equal(t, types.DefaultClassicalPolicy(), *types.DefaultGenesisState().ClassicalPolicy)
	require.Equal(t, types.EmptyGuardianSet(), *types.DefaultGenesisState().GuardianSet)

	require.NoError(t, withClassical(nil, nil).Validate(), "a genesis written before the classical fields existed loads")
	require.NoError(t, withClassical(&frozenBoth, &set, approval(addrs[0])).Validate())
	require.ErrorIs(t, withClassical(&enroll, nil).Validate(), types.ErrClassicalModeUnavailable)
	require.ErrorIs(t, withClassical(nil, &badSet).Validate(), types.ErrInvalidGuardianSet)
	require.ErrorIs(t, withClassical(nil, &set, approval(addrs[3])).Validate(), types.ErrNotGuardian)
	require.ErrorIs(t, withClassical(nil, nil, approval(addrs[0])).Validate(), types.ErrNotGuardian, "no approvals without guardians")
	require.ErrorIs(t, withClassical(nil, &set, approval(addrs[0]), approval(addrs[0])).Validate(), types.ErrInvalidGuardianSet)

	bad := approval(addrs[1])
	bad.Target = enroll
	require.ErrorIs(t, withClassical(nil, &set, bad).Validate(), types.ErrClassicalModeUnavailable)
}

func TestGuardianApprovalKey(t *testing.T) {
	addr := []byte{1, 2, 3}
	require.Equal(t, []byte{0x06, 1, 2, 3}, types.GuardianApprovalKey(addr))
	require.Equal(t, []byte{0x04}, types.KeyClassicalPolicy)
	require.Equal(t, []byte{0x05}, types.KeyGuardianSet)
}
