package keeper_test

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/cosmos/cosmos-sdk/crypto/keys/mldsa65"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	"github.com/cosmos/cosmos-sdk/x/authz"

	xionapp "github.com/burnt-labs/xion/app"
	"github.com/burnt-labs/xion/x/abstractaccount"
	"github.com/burnt-labs/xion/x/abstractaccount/keeper"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

const (
	cAllowed = types.CLASSICAL_MODE_ALLOWED
	cEnroll  = types.CLASSICAL_MODE_ENROLL_ONLY
	cFrozen  = types.CLASSICAL_MODE_FROZEN
)

func classicalPolicy(smart, base types.ClassicalMode) types.ClassicalPolicy {
	return types.ClassicalPolicy{SmartAccounts: smart, BaseAccounts: base}
}

// accountWithPubKey stores a base account holding pk and returns its address.
func accountWithPubKey(t *testing.T, app *xionapp.WasmApp, ctx sdk.Context, pk cryptotypes.PubKey) string {
	t.Helper()
	addr := sdk.AccAddress(pk.Address())
	acc := app.AccountKeeper.NewAccountWithAddress(ctx, addr)
	require.NoError(t, acc.SetPubKey(pk))
	app.AccountKeeper.SetAccount(ctx, acc)
	return addr.String()
}

func mldsaGuardian(t *testing.T, app *xionapp.WasmApp, ctx sdk.Context) string {
	t.Helper()
	sk, err := mldsa65.GenPrivKey()
	require.NoError(t, err)
	return accountWithPubKey(t, app, ctx, sk.PubKey())
}

// guardianFixture installs a 2-of-3 guardian set of ML-DSA-65 accounts with a
// 24h approval TTL.
func guardianFixture(t *testing.T) (*xionapp.WasmApp, sdk.Context, types.MsgServer, []string) {
	t.Helper()
	app := xionapp.Setup(t)
	ctx := app.NewContext(false).WithBlockTime(time.Unix(1_800_000_000, 0).UTC())
	ms := keeper.NewMsgServerImpl(app.AbstractAccountKeeper)

	guardians := []string{mldsaGuardian(t, app, ctx), mldsaGuardian(t, app, ctx), mldsaGuardian(t, app, ctx)}
	sort.Strings(guardians)
	_, err := ms.UpdateGuardianSet(ctx, &types.MsgUpdateGuardianSet{
		Authority:   authority,
		GuardianSet: types.GuardianSet{Guardians: guardians, Threshold: 2, ApprovalTtl: 24 * time.Hour},
	})
	require.NoError(t, err)
	return app, ctx, ms, guardians
}

// approve sends guardian's approval as if guardian signed the transaction
// itself, as the ante handler records it.
func approve(ctx sdk.Context, ms types.MsgServer, guardian string, target types.ClassicalPolicy) (*types.MsgGuardianApproveResponse, error) {
	msg := &types.MsgGuardianApprove{Guardian: guardian, Target: target}
	ctx = types.WithTxSigners(ctx, [][]byte{sdk.MustAccAddressFromBech32(guardian)})
	return ms.GuardianApprove(types.WithTxMsgs(ctx, []sdk.Msg{msg}), msg)
}

// TestGuardianApproveRequiresTheGuardianToSignTheTx covers approvals that run
// as the guardian without the guardian's key signing the transaction: no
// recorded signers (a contract, interchain accounts or governance dispatching
// the message), someone else's signature, and an authz grantee executing the
// guardian's grant.
func TestGuardianApproveRequiresTheGuardianToSignTheTx(t *testing.T) {
	app, ctx, ms, g := guardianFixture(t)
	k := app.AbstractAccountKeeper
	frozenBoth := classicalPolicy(cFrozen, cFrozen)
	msg := func(guardian string) *types.MsgGuardianApprove {
		return &types.MsgGuardianApprove{Guardian: guardian, Target: frozenBoth}
	}

	_, err := ms.GuardianApprove(ctx, msg(g[0]))
	require.ErrorIs(t, err, types.ErrGuardianNotTxSigner, "no recorded signers")

	grantee := sdk.MustAccAddressFromBech32(accountWithPubKey(t, app, ctx, secp256k1.GenPrivKey().PubKey()))
	own := msg(g[0])
	_, err = ms.GuardianApprove(types.WithTxMsgs(types.WithTxSigners(ctx, [][]byte{grantee}), []sdk.Msg{own}), own)
	require.ErrorIs(t, err, types.ErrGuardianNotTxSigner, "signed by someone else")

	guardianSigns := types.WithTxSigners(ctx, [][]byte{sdk.MustAccAddressFromBech32(g[0])})
	_, err = ms.GuardianApprove(types.WithTxMsgs(guardianSigns, []sdk.Msg{own}), msg(g[0]))
	require.ErrorIs(t, err, types.ErrGuardianNotTxSigner, "dispatched in a transaction the guardian signs")

	// A classical grantee holding a GenericAuthorization for MsgGuardianApprove
	// from each guardian cannot reach the threshold through authz.
	exp := ctx.BlockTime().Add(time.Hour)
	execCtx := types.WithTxSigners(ctx, [][]byte{grantee})
	for _, guardian := range g[:2] {
		granter := sdk.MustAccAddressFromBech32(guardian)
		require.NoError(t, app.AuthzKeeper.SaveGrant(ctx, grantee, granter,
			authz.NewGenericAuthorization(sdk.MsgTypeURL(&types.MsgGuardianApprove{})), &exp))
		_, err = app.AuthzKeeper.DispatchActions(execCtx, grantee, []sdk.Msg{msg(guardian)})
		require.ErrorIs(t, err, types.ErrGuardianNotTxSigner, "authz exec for %s", guardian)
	}

	require.Empty(t, k.GetGuardianApprovals(ctx))
	require.Equal(t, types.DefaultClassicalPolicy(), k.GetClassicalPolicy(ctx))

	// The same approvals pass when each guardian co-signs the transaction.
	res, err := approve(ctx, ms, g[0], frozenBoth)
	require.NoError(t, err)
	require.False(t, res.Applied)
	res, err = approve(ctx, ms, g[1], frozenBoth)
	require.NoError(t, err)
	require.True(t, res.Applied)
}

func TestGuardianApproveThreshold(t *testing.T) {
	app, ctx, ms, g := guardianFixture(t)
	k := app.AbstractAccountKeeper
	frozenBoth := classicalPolicy(cFrozen, cFrozen)

	// m-1 approvals do not change the policy.
	res, err := approve(ctx, ms, g[0], frozenBoth)
	require.NoError(t, err)
	require.False(t, res.Applied)
	require.Equal(t, uint32(1), res.MatchingApprovals)
	require.Equal(t, types.DefaultClassicalPolicy(), k.GetClassicalPolicy(ctx))
	require.Len(t, k.GetGuardianApprovals(ctx), 1)

	// Approving again replaces the guardian's own approval; it still counts once.
	res, err = approve(ctx, ms, g[0], frozenBoth)
	require.NoError(t, err)
	require.False(t, res.Applied)
	require.Equal(t, uint32(1), res.MatchingApprovals)

	// m approvals apply the target and clear every approval.
	res, err = approve(ctx, ms, g[1], frozenBoth)
	require.NoError(t, err)
	require.True(t, res.Applied)
	require.Equal(t, uint32(2), res.MatchingApprovals)
	require.Equal(t, frozenBoth, k.GetClassicalPolicy(ctx))
	require.Empty(t, k.GetGuardianApprovals(ctx))

	// No guardian action loosens, and re-approving the current policy is not a
	// tightening either.
	_, err = approve(ctx, ms, g[2], classicalPolicy(cAllowed, cAllowed))
	require.ErrorIs(t, err, types.ErrPolicyNotTighter)
	_, err = approve(ctx, ms, g[2], classicalPolicy(cFrozen, cAllowed))
	require.ErrorIs(t, err, types.ErrPolicyNotTighter)
	_, err = approve(ctx, ms, g[2], frozenBoth)
	require.ErrorIs(t, err, types.ErrPolicyNotTighter)
	require.Equal(t, frozenBoth, k.GetClassicalPolicy(ctx))
}

func TestGuardianApproveDifferentTargetsDoNotCombine(t *testing.T) {
	app, ctx, ms, g := guardianFixture(t)

	res, err := approve(ctx, ms, g[0], classicalPolicy(cFrozen, cAllowed))
	require.NoError(t, err)
	require.False(t, res.Applied)
	res, err = approve(ctx, ms, g[1], classicalPolicy(cAllowed, cFrozen))
	require.NoError(t, err)
	require.False(t, res.Applied)
	require.Equal(t, uint32(1), res.MatchingApprovals)

	require.Equal(t, types.DefaultClassicalPolicy(), app.AbstractAccountKeeper.GetClassicalPolicy(ctx))
	require.Len(t, app.AbstractAccountKeeper.GetGuardianApprovals(ctx), 2)
}

func TestGuardianApproveExpiredApprovalDoesNotCount(t *testing.T) {
	app, ctx, ms, g := guardianFixture(t)
	frozenBoth := classicalPolicy(cFrozen, cFrozen)

	_, err := approve(ctx, ms, g[0], frozenBoth)
	require.NoError(t, err)

	later := ctx.WithBlockTime(ctx.BlockTime().Add(25 * time.Hour))
	res, err := approve(later, ms, g[1], frozenBoth)
	require.NoError(t, err)
	require.False(t, res.Applied)
	require.Equal(t, uint32(1), res.MatchingApprovals)
	require.Equal(t, types.DefaultClassicalPolicy(), app.AbstractAccountKeeper.GetClassicalPolicy(later))

	// Exactly at the TTL the approval no longer counts either.
	_, ctx2, ms2, g2 := guardianFixture(t)
	_, err = approve(ctx2, ms2, g2[0], frozenBoth)
	require.NoError(t, err)
	res, err = approve(ctx2.WithBlockTime(ctx2.BlockTime().Add(24*time.Hour)), ms2, g2[1], frozenBoth)
	require.NoError(t, err)
	require.False(t, res.Applied)

	// Just inside the TTL it does.
	app3, ctx3, ms3, g3 := guardianFixture(t)
	_, err = approve(ctx3, ms3, g3[0], frozenBoth)
	require.NoError(t, err)
	inside := ctx3.WithBlockTime(ctx3.BlockTime().Add(24*time.Hour - time.Second))
	res, err = approve(inside, ms3, g3[1], frozenBoth)
	require.NoError(t, err)
	require.True(t, res.Applied)
	require.Equal(t, frozenBoth, app3.AbstractAccountKeeper.GetClassicalPolicy(inside))
}

func TestGuardianApproveRejectsNonGuardiansAndClassicalKeys(t *testing.T) {
	app, ctx, ms, _ := guardianFixture(t)
	frozenBoth := classicalPolicy(cFrozen, cFrozen)

	outsider := mldsaGuardian(t, app, ctx)
	_, err := approve(ctx, ms, outsider, frozenBoth)
	require.ErrorIs(t, err, types.ErrNotGuardian)

	// Members whose accounts are not ML-DSA-65 base accounts.
	secpMember := accountWithPubKey(t, app, ctx, secp256k1.GenPrivKey().PubKey())
	smartBase := app.AccountKeeper.NewAccountWithAddress(ctx, xionapp.RandomAccAddress())
	smartMember := smartBase.GetAddress().String()
	app.AccountKeeper.SetAccount(ctx, types.NewAbstractAccountFromAccount(smartBase))
	missingMember := xionapp.RandomAccAddress().String()

	members := []string{secpMember, smartMember, missingMember}
	sort.Strings(members)
	_, err = ms.UpdateGuardianSet(ctx, &types.MsgUpdateGuardianSet{
		Authority:   authority,
		GuardianSet: types.GuardianSet{Guardians: members, Threshold: 1, ApprovalTtl: time.Hour},
	})
	require.NoError(t, err)

	for name, member := range map[string]string{"secp256k1": secpMember, "smart account": smartMember, "no account": missingMember} {
		_, err = approve(ctx, ms, member, frozenBoth)
		require.ErrorIs(t, err, types.ErrGuardianKeyNotPostQuantum, name)
	}
	require.Equal(t, types.DefaultClassicalPolicy(), app.AbstractAccountKeeper.GetClassicalPolicy(ctx))
}

func TestGuardianApproveWithEmptyGuardianSet(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	ms := keeper.NewMsgServerImpl(app.AbstractAccountKeeper)

	_, err := approve(ctx, ms, mldsaGuardian(t, app, ctx), classicalPolicy(cFrozen, cFrozen))
	require.ErrorIs(t, err, types.ErrNotGuardian)
}

func TestEnrollOnlyIsUnavailable(t *testing.T) {
	_, ctx, ms, g := guardianFixture(t)

	_, err := approve(ctx, ms, g[0], classicalPolicy(cEnroll, cAllowed))
	require.ErrorIs(t, err, types.ErrClassicalModeUnavailable)
	_, err = ms.SetClassicalPolicy(ctx, &types.MsgSetClassicalPolicy{Authority: authority, Policy: classicalPolicy(cAllowed, cEnroll)})
	require.ErrorIs(t, err, types.ErrClassicalModeUnavailable)
}

func TestSetClassicalPolicyByGovernance(t *testing.T) {
	app, ctx, ms, g := guardianFixture(t)
	k := app.AbstractAccountKeeper

	_, err := ms.SetClassicalPolicy(ctx, &types.MsgSetClassicalPolicy{Authority: g[0], Policy: classicalPolicy(cFrozen, cFrozen)})
	require.ErrorIs(t, err, sdkerrors.ErrUnauthorized)
	require.Equal(t, types.DefaultClassicalPolicy(), k.GetClassicalPolicy(ctx))

	_, err = ms.SetClassicalPolicy(ctx, &types.MsgSetClassicalPolicy{Authority: authority, Policy: classicalPolicy(cFrozen, cFrozen)})
	require.NoError(t, err)
	require.Equal(t, classicalPolicy(cFrozen, cFrozen), k.GetClassicalPolicy(ctx))

	// A pending approval is cleared when governance loosens the policy.
	_, err = ms.SetClassicalPolicy(ctx, &types.MsgSetClassicalPolicy{Authority: authority, Policy: classicalPolicy(cFrozen, cAllowed)})
	require.NoError(t, err)
	_, err = approve(ctx, ms, g[0], classicalPolicy(cFrozen, cFrozen))
	require.NoError(t, err)
	require.Len(t, k.GetGuardianApprovals(ctx), 1)

	ctx = ctx.WithEventManager(sdk.NewEventManager())
	_, err = ms.SetClassicalPolicy(ctx, &types.MsgSetClassicalPolicy{Authority: authority, Policy: classicalPolicy(cAllowed, cAllowed)})
	require.NoError(t, err)
	require.Equal(t, types.DefaultClassicalPolicy(), k.GetClassicalPolicy(ctx))
	require.Empty(t, k.GetGuardianApprovals(ctx))
	requireEvent(t, ctx, "abstractaccount.v1.EventClassicalPolicyChanged", `"governance"`)
}

func TestUpdateGuardianSet(t *testing.T) {
	app, ctx, ms, g := guardianFixture(t)
	k := app.AbstractAccountKeeper

	_, err := approve(ctx, ms, g[0], classicalPolicy(cFrozen, cFrozen))
	require.NoError(t, err)
	require.Len(t, k.GetGuardianApprovals(ctx), 1)

	_, err = ms.UpdateGuardianSet(ctx, &types.MsgUpdateGuardianSet{Authority: g[0], GuardianSet: types.EmptyGuardianSet()})
	require.ErrorIs(t, err, sdkerrors.ErrUnauthorized)

	_, err = ms.UpdateGuardianSet(ctx, &types.MsgUpdateGuardianSet{Authority: authority, GuardianSet: types.GuardianSet{Threshold: 1}})
	require.ErrorIs(t, err, types.ErrInvalidGuardianSet)

	ctx = ctx.WithEventManager(sdk.NewEventManager())
	newSet := types.GuardianSet{Guardians: g[:2], Threshold: 2, ApprovalTtl: time.Hour}
	_, err = ms.UpdateGuardianSet(ctx, &types.MsgUpdateGuardianSet{Authority: authority, GuardianSet: newSet})
	require.NoError(t, err)
	require.Equal(t, newSet, k.GetGuardianSet(ctx))
	require.Empty(t, k.GetGuardianApprovals(ctx), "replacing the set clears pending approvals")
	requireEvent(t, ctx, "abstractaccount.v1.EventGuardianSetUpdated", g[0])
}

func TestGuardianApproveEmitsEvents(t *testing.T) {
	_, ctx, ms, g := guardianFixture(t)
	frozenBoth := classicalPolicy(cFrozen, cFrozen)

	ctx = ctx.WithEventManager(sdk.NewEventManager())
	_, err := approve(ctx, ms, g[0], frozenBoth)
	require.NoError(t, err)
	requireEvent(t, ctx, "abstractaccount.v1.EventGuardianApproval", g[0])

	ctx = ctx.WithEventManager(sdk.NewEventManager())
	_, err = approve(ctx, ms, g[1], frozenBoth)
	require.NoError(t, err)
	requireEvent(t, ctx, "abstractaccount.v1.EventClassicalPolicyChanged", `"guardians"`)
}

func requireEvent(t *testing.T, ctx sdk.Context, eventType, attrSubstring string) {
	t.Helper()
	for _, ev := range ctx.EventManager().Events() {
		if ev.Type != eventType {
			continue
		}
		for _, attr := range ev.Attributes {
			if strings.Contains(attr.Value, attrSubstring) {
				return
			}
		}
	}
	t.Fatalf("no %s event with an attribute containing %s", eventType, attrSubstring)
}

func TestClassicalPolicyQuery(t *testing.T) {
	app, ctx, ms, g := guardianFixture(t)
	_, err := approve(ctx, ms, g[0], classicalPolicy(cFrozen, cAllowed))
	require.NoError(t, err)

	res, err := keeper.NewQueryServerImpl(app.AbstractAccountKeeper).ClassicalPolicy(ctx, &types.QueryClassicalPolicyRequest{})
	require.NoError(t, err)
	require.Equal(t, types.DefaultClassicalPolicy(), res.Policy)
	require.Equal(t, g, res.GuardianSet.Guardians)
	require.Len(t, res.Approvals, 1)
	require.Equal(t, g[0], res.Approvals[0].Guardian)
	require.Equal(t, ctx.BlockTime(), res.Approvals[0].SubmittedAt)
}

func TestClassicalPolicyForAnteIsGasFree(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false).WithGasMeter(storetypes.NewGasMeter(1_000_000))
	require.NoError(t, app.AbstractAccountKeeper.SetClassicalPolicy(ctx, classicalPolicy(cFrozen, cAllowed)))

	before := ctx.GasMeter().GasConsumed()
	require.Equal(t, classicalPolicy(cFrozen, cAllowed), app.AbstractAccountKeeper.ClassicalPolicyForAnte(ctx))
	require.Equal(t, before, ctx.GasMeter().GasConsumed())

	// The ordinary getter is metered, which is what makes the check above
	// meaningful.
	app.AbstractAccountKeeper.GetClassicalPolicy(ctx)
	require.Greater(t, ctx.GasMeter().GasConsumed(), before)
}

// --------------------------------- Genesis ----------------------------------

func TestClassicalGenesisRoundTripThroughAppModule(t *testing.T) {
	app1, ctx1, ms, g := guardianFixture(t)
	_, err := ms.SetClassicalPolicy(ctx1, &types.MsgSetClassicalPolicy{Authority: authority, Policy: classicalPolicy(cFrozen, cAllowed)})
	require.NoError(t, err)
	_, err = approve(ctx1, ms, g[1], classicalPolicy(cFrozen, cFrozen))
	require.NoError(t, err)

	wantPolicy := app1.AbstractAccountKeeper.GetClassicalPolicy(ctx1)
	wantSet := app1.AbstractAccountKeeper.GetGuardianSet(ctx1)
	wantApprovals := app1.AbstractAccountKeeper.GetGuardianApprovals(ctx1)
	require.Len(t, wantApprovals, 1)

	cdc := app1.AppCodec()
	exported := abstractaccount.NewAppModule(app1.AbstractAccountKeeper).ExportGenesis(ctx1, cdc)

	app2 := xionapp.Setup(t)
	ctx2 := app2.NewContext(false)
	abstractaccount.NewAppModule(app2.AbstractAccountKeeper).InitGenesis(ctx2, cdc, exported)

	require.Equal(t, wantPolicy, app2.AbstractAccountKeeper.GetClassicalPolicy(ctx2))
	require.Equal(t, wantSet, app2.AbstractAccountKeeper.GetGuardianSet(ctx2))
	require.Equal(t, wantApprovals, app2.AbstractAccountKeeper.GetGuardianApprovals(ctx2))

	reexported := abstractaccount.NewAppModule(app2.AbstractAccountKeeper).ExportGenesis(ctx2, cdc)
	require.JSONEq(t, string(exported), string(reexported))
}

func TestClassicalGenesisFromBeforeTheClassicalFields(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)
	cdc := app.AppCodec()

	// A genesis exported before this release has no classical fields.
	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(cdc.MustMarshalJSON(types.NewGenesisState(1, types.DefaultParams())), &raw))
	delete(raw, "classical_policy")
	delete(raw, "guardian_set")
	delete(raw, "guardian_approvals")
	legacy, err := json.Marshal(raw)
	require.NoError(t, err)

	// Store a frozen policy first, so the test sees InitGenesis write the default.
	require.NoError(t, app.AbstractAccountKeeper.SetClassicalPolicy(ctx, classicalPolicy(cFrozen, cFrozen)))
	abstractaccount.NewAppModule(app.AbstractAccountKeeper).InitGenesis(ctx, cdc, legacy)

	require.Equal(t, types.DefaultClassicalPolicy(), app.AbstractAccountKeeper.GetClassicalPolicy(ctx))
	require.Equal(t, types.EmptyGuardianSet(), app.AbstractAccountKeeper.GetGuardianSet(ctx))
	require.Empty(t, app.AbstractAccountKeeper.GetGuardianApprovals(ctx))
}

func TestInitGenesisRejectsApprovalFromNonGuardian(t *testing.T) {
	app := xionapp.Setup(t)
	ctx := app.NewContext(false)

	gs := types.NewGenesisState(1, types.DefaultParams())
	gs.GuardianApprovals = []types.GuardianApproval{{
		Guardian: xionapp.RandomAccAddress().String(),
		Target:   classicalPolicy(cFrozen, cFrozen),
	}}
	require.Panics(t, func() { app.AbstractAccountKeeper.InitGenesis(ctx, gs) })
}
