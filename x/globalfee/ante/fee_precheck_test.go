package ante_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	errorsmod "cosmossdk.io/errors"
	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	"github.com/cosmos/cosmos-sdk/x/authz"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	"github.com/cosmos/cosmos-sdk/x/feegrant"

	"github.com/burnt-labs/xion/x/globalfee/ante"
	"github.com/burnt-labs/xion/x/globalfee/types"
	jwktypes "github.com/burnt-labs/xion/x/jwk/types"
	xiontypes "github.com/burnt-labs/xion/x/xion/types"
)

// precheckState backs every keeper interface the bypass pre-check reads.
type precheckState struct {
	spendable    map[string]sdk.Coins
	blocked      map[string]bool
	sendDisabled map[string]bool
	minimums     sdk.Coins
	percentage   int64 // platform fee in basis points
	grants       map[string]bool
	allowances   map[string]bool
	audiences    map[string]jwktypes.Audience
	claims       map[string]string
}

func newPrecheckState() *precheckState {
	return &precheckState{
		spendable:    map[string]sdk.Coins{},
		blocked:      map[string]bool{},
		sendDisabled: map[string]bool{},
		minimums:     sdk.NewCoins(sdk.NewInt64Coin("uxion", 10_000)),
		grants:       map[string]bool{},
		allowances:   map[string]bool{},
		audiences:    map[string]jwktypes.Audience{},
		claims:       map[string]string{},
	}
}

func (s *precheckState) SpendableCoin(_ context.Context, addr sdk.AccAddress, denom string) sdk.Coin {
	return sdk.NewCoin(denom, s.spendable[addr.String()].AmountOf(denom))
}

func (s *precheckState) IsSendEnabledCoins(_ context.Context, coins ...sdk.Coin) error {
	for _, c := range coins {
		if s.sendDisabled[c.Denom] {
			return banktypes.ErrSendDisabled.Wrapf("%s transfers are currently disabled", c.Denom)
		}
	}
	return nil
}

func (s *precheckState) BlockedAddr(addr sdk.AccAddress) bool { return s.blocked[addr.String()] }

func (s *precheckState) GetPlatformMinimums(sdk.Context) (sdk.Coins, error) { return s.minimums, nil }

func (s *precheckState) GetPlatformPercentage(sdk.Context) math.Int {
	return math.NewInt(s.percentage)
}

func (s *precheckState) GetAuthorization(_ context.Context, grantee, granter sdk.AccAddress, msgType string) (authz.Authorization, *time.Time) {
	if s.grants[granter.String()+"|"+grantee.String()+"|"+msgType] {
		return authz.NewGenericAuthorization(msgType), nil
	}
	return nil, nil
}

func (s *precheckState) GetAllowance(_ context.Context, granter, grantee sdk.AccAddress) (feegrant.FeeAllowanceI, error) {
	if s.allowances[granter.String()+"|"+grantee.String()] {
		return &feegrant.BasicAllowance{}, nil
	}
	return nil, fmt.Errorf("fee-grant not found")
}

func (s *precheckState) GetAudience(_ sdk.Context, aud string) (jwktypes.Audience, bool) {
	a, ok := s.audiences[aud]
	return a, ok
}

func (s *precheckState) GetAudienceClaim(_ sdk.Context, hash []byte) (jwktypes.AudienceClaim, bool) {
	signer, ok := s.claims[hex.EncodeToString(hash)]
	return jwktypes.AudienceClaim{Signer: signer}, ok
}

func (s *precheckState) keepers() ante.BypassPrecheckKeepers {
	return ante.BypassPrecheckKeepers{Bank: s, Authz: s, Feegrant: s, Xion: s, Jwk: s}
}

func testAddr(name string) sdk.AccAddress {
	return sdk.AccAddress([]byte(fmt.Sprintf("%-20s", name)))
}

func TestBypassPrecheck(t *testing.T) {
	sender := testAddr("sender")
	receiver := testAddr("receiver")
	granter := testAddr("granter")
	grantee := testAddr("grantee")
	admin := testAddr("admin")
	stranger := testAddr("stranger")

	sendType := sdk.MsgTypeURL(&banktypes.MsgSend{})
	audHash := sha256.Sum256([]byte("aud-1"))

	uxion := func(amt int64) sdk.Coins { return sdk.NewCoins(sdk.NewInt64Coin("uxion", amt)) }
	send := func(from, to sdk.AccAddress, amt sdk.Coins) sdk.Msg {
		return &xiontypes.MsgSend{FromAddress: from.String(), ToAddress: to.String(), Amount: amt}
	}
	multiSend := func(from sdk.AccAddress, amt sdk.Coins) sdk.Msg {
		return &xiontypes.MsgMultiSend{
			Inputs:  []banktypes.Input{banktypes.NewInput(from, amt)},
			Outputs: []banktypes.Output{banktypes.NewOutput(receiver, amt)},
		}
	}
	revoke := func(msgType string) sdk.Msg {
		return &authz.MsgRevoke{Granter: granter.String(), Grantee: grantee.String(), MsgTypeUrl: msgType}
	}
	revokeAllowance := &feegrant.MsgRevokeAllowance{Granter: granter.String(), Grantee: grantee.String()}

	state := func() *precheckState {
		s := newPrecheckState()
		s.spendable[sender.String()] = uxion(50_000)
		s.blocked[testAddr("module").String()] = true
		s.grants[granter.String()+"|"+grantee.String()+"|"+sendType] = true
		s.allowances[testAddr("other").String()+"|"+grantee.String()] = true
		s.audiences["aud-1"] = jwktypes.Audience{Aud: "aud-1", Admin: admin.String()}
		s.claims[hex.EncodeToString(audHash[:])] = admin.String()
		return s
	}

	rejected := []struct {
		name   string
		msgs   []sdk.Msg
		reason string
	}{
		{"MsgSend below the platform minimum", []sdk.Msg{send(sender, receiver, uxion(9_999))}, "platform minimum"},
		{"MsgSend in a denom with no platform minimum", []sdk.Msg{send(sender, receiver, sdk.NewCoins(sdk.NewInt64Coin("uatom", 20_000)))}, "platform minimum"},
		{"MsgSend above the spendable balance", []sdk.Msg{send(sender, receiver, uxion(50_001))}, "spendable"},
		{"MsgSend from an account with no balance", []sdk.Msg{send(stranger, receiver, uxion(10_000))}, "spendable"},
		{"MsgSends whose sum is above the spendable balance", []sdk.Msg{send(sender, receiver, uxion(30_000)), send(sender, stranger, uxion(30_000))}, "spendable"},
		{"MsgSend to a blocked address", []sdk.Msg{send(sender, testAddr("module"), uxion(10_000))}, "not allowed to receive funds"},
		{"MultiSend input above the spendable balance", []sdk.Msg{multiSend(sender, uxion(60_000))}, "spendable"},
		{"MultiSend input below the platform minimum", []sdk.Msg{multiSend(sender, uxion(5_000))}, "platform minimum"},
		{"MultiSend with no input", []sdk.Msg{&xiontypes.MsgMultiSend{}}, "exactly one input"},
		{"MsgRevoke with no grant", []sdk.Msg{revoke("/cosmos.gov.v1.MsgVote")}, "no authorization"},
		{"MsgRevoke of the same grant twice", []sdk.Msg{revoke(sendType), revoke(sendType)}, "more than once"},
		{"MsgRevokeAllowance with no allowance", []sdk.Msg{revokeAllowance}, "no fee allowance"},
		{"MsgDeleteAudience by a non-admin", []sdk.Msg{&jwktypes.MsgDeleteAudience{Admin: stranger.String(), Aud: "aud-1"}}, "not the audience admin"},
		{"MsgDeleteAudience of a missing audience", []sdk.Msg{&jwktypes.MsgDeleteAudience{Admin: admin.String(), Aud: "aud-2"}}, "does not exist"},
		{"MsgDeleteAudienceClaim by a non-admin", []sdk.Msg{&jwktypes.MsgDeleteAudienceClaim{Admin: stranger.String(), AudHash: audHash[:]}}, "not the claim signer"},
		{"MsgDeleteAudienceClaim of a missing claim", []sdk.Msg{&jwktypes.MsgDeleteAudienceClaim{Admin: admin.String(), AudHash: []byte("missing")}}, "does not exist"},
		{"MsgDeleteAudienceClaim after MsgDeleteAudience removed it", []sdk.Msg{
			&jwktypes.MsgDeleteAudience{Admin: admin.String(), Aud: "aud-1"},
			&jwktypes.MsgDeleteAudienceClaim{Admin: admin.String(), AudHash: audHash[:]},
		}, "more than once"},
	}

	passed := []struct {
		name string
		msgs []sdk.Msg
	}{
		{"MsgSend that meets the minimum and the balance", []sdk.Msg{send(sender, receiver, uxion(50_000))}},
		{"MultiSend within the balance", []sdk.Msg{multiSend(sender, uxion(20_000))}},
		{"MsgRevoke with a grant", []sdk.Msg{revoke(sendType)}},
		{"MsgDeleteAudience by the admin", []sdk.Msg{&jwktypes.MsgDeleteAudience{Admin: admin.String(), Aud: "aud-1"}}},
		{"MsgDeleteAudienceClaim by the signer", []sdk.Msg{&jwktypes.MsgDeleteAudienceClaim{Admin: admin.String(), AudHash: audHash[:]}}},
		{"bypass type the pre-check does not cover", []sdk.Msg{&banktypes.MsgSend{}}},
	}

	params := &types.Params{
		MinimumGasPrices: sdk.DecCoins{sdk.NewDecCoinFromDec("uxion", math.LegacyNewDecWithPrec(1, 3))},
		BypassMinFeeMsgTypes: append(append([]string{}, types.DefaultBypassMinFeeMsgTypes...),
			sdk.MsgTypeURL(&banktypes.MsgSend{})),
		MaxTotalBypassMinFeeMsgGasUsage: types.DefaultmaxTotalBypassMinFeeMsgGasUsage,
	}

	run := func(t *testing.T, ctx sdk.Context, decorator ante.FeeDecorator, msgs []sdk.Msg, fee sdk.Coins) (bool, error) {
		t.Helper()
		called := false
		_, err := decorator.AnteHandle(ctx, mockFeeTx{gas: 200_000, fees: fee, msgs: msgs}, false, func(ctx sdk.Context, _ sdk.Tx, _ bool) (sdk.Context, error) {
			called = true
			return ctx, nil
		})
		return called, err
	}

	for _, checkTx := range []bool{true, false} {
		mode := map[bool]string{true: "CheckTx", false: "DeliverTx"}[checkTx]

		for _, tc := range rejected {
			t.Run(mode+"/zero fee/"+tc.name, func(t *testing.T) {
				decorator, ctx := newBypassDecorator(t, params)
				decorator = decorator.WithBypassPrecheck(state().keepers())
				called, err := run(t, ctx.WithIsCheckTx(checkTx), decorator, tc.msgs, nil)
				require.Error(t, err)
				require.False(t, called, "next handler must not run")
				require.True(t, errorsmod.IsOf(err, sdkerrors.ErrInsufficientFee), "got %v", err)
				require.Contains(t, err.Error(), "zero-fee bypass message would fail")
				require.Contains(t, err.Error(), tc.reason)
			})

			t.Run(mode+"/with fee/"+tc.name, func(t *testing.T) {
				decorator, ctx := newBypassDecorator(t, params)
				decorator = decorator.WithBypassPrecheck(state().keepers())
				called, err := run(t, ctx.WithIsCheckTx(checkTx), decorator, tc.msgs, uxion(200))
				require.NoError(t, err)
				require.True(t, called)
			})
		}

		for _, tc := range passed {
			t.Run(mode+"/zero fee/"+tc.name, func(t *testing.T) {
				decorator, ctx := newBypassDecorator(t, params)
				decorator = decorator.WithBypassPrecheck(state().keepers())
				called, err := run(t, ctx.WithIsCheckTx(checkTx), decorator, tc.msgs, nil)
				require.NoError(t, err)
				require.True(t, called)
			})
		}
	}

	t.Run("simulation skips the pre-check", func(t *testing.T) {
		decorator, ctx := newBypassDecorator(t, params)
		decorator = decorator.WithBypassPrecheck(state().keepers())
		called := false
		_, err := decorator.AnteHandle(ctx, mockFeeTx{gas: 200_000, msgs: []sdk.Msg{send(sender, receiver, uxion(1))}}, true, func(ctx sdk.Context, _ sdk.Tx, _ bool) (sdk.Context, error) {
			called = true
			return ctx, nil
		})
		require.NoError(t, err)
		require.True(t, called)
	})

	t.Run("send-disabled denom is rejected", func(t *testing.T) {
		s := state()
		s.sendDisabled["uxion"] = true
		decorator, ctx := newBypassDecorator(t, params)
		decorator = decorator.WithBypassPrecheck(s.keepers())
		called, err := run(t, ctx, decorator, []sdk.Msg{send(sender, receiver, uxion(10_000))}, nil)
		require.ErrorContains(t, err, "transfers are currently disabled")
		require.False(t, called)
	})
}

// Messages run in order, so a send may spend what an earlier message in the same
// tx paid to its sender, less the platform fee. sender starts with 100,000 uxion
// and everyone else with nothing.
func TestBypassPrecheckCountsEarlierCredits(t *testing.T) {
	a, b, c := testAddr("sender"), testAddr("b"), testAddr("c")
	unknown := &banktypes.MsgSend{}

	uxion := func(amt int64) sdk.Coins { return sdk.NewCoins(sdk.NewInt64Coin("uxion", amt)) }
	send := func(from, to sdk.AccAddress, amt int64) sdk.Msg {
		return &xiontypes.MsgSend{FromAddress: from.String(), ToAddress: to.String(), Amount: uxion(amt)}
	}
	multiSend := func(from sdk.AccAddress, outs ...banktypes.Output) sdk.Msg {
		var total sdk.Coins
		for _, out := range outs {
			total = total.Add(out.Coins...)
		}
		return &xiontypes.MsgMultiSend{Inputs: []banktypes.Input{banktypes.NewInput(from, total)}, Outputs: outs}
	}
	out := func(to sdk.AccAddress, amt int64) banktypes.Output { return banktypes.NewOutput(to, uxion(amt)) }

	for _, tc := range []struct {
		name       string
		percentage int64
		msgs       []sdk.Msg
		reason     string // empty when the tx must pass
	}{
		{"A to B to C, no platform fee", 0, []sdk.Msg{send(a, b, 100_000), send(b, c, 100_000)}, ""},
		{"A to B to C within what is left after the fee", 100, []sdk.Msg{send(a, b, 100_000), send(b, c, 99_000)}, ""},
		{"A to B to C above what is left after the fee", 100, []sdk.Msg{send(a, b, 100_000), send(b, c, 99_001)}, "needs 99001uxion"},
		{"credit arrives after the send that needs it", 0, []sdk.Msg{send(b, c, 100_000), send(a, b, 100_000)}, "needs 100000uxion"},
		{"a credit is spent only once", 0, []sdk.Msg{send(a, b, 100_000), send(b, c, 60_000), send(b, c, 60_000)}, "needs 60000uxion"},
		{"credit to another account does not help the sender", 0, []sdk.Msg{send(a, b, 60_000), send(a, c, 60_000)}, "needs 60000uxion"},
		{"self-sends, no platform fee", 0, []sdk.Msg{send(a, a, 100_000), send(a, a, 100_000), send(a, a, 100_000)}, ""},
		{"self-sends that still cover the amount after each fee", 100, []sdk.Msg{send(a, a, 90_000), send(a, a, 90_000)}, ""},
		{"self-sends that the fee leaves short", 100, []sdk.Msg{send(a, a, 100_000), send(a, a, 100_000)}, "needs 100000uxion"},
		{"multi-send funds a later send", 0, []sdk.Msg{multiSend(a, out(b, 50_000), out(c, 50_000)), send(b, c, 50_000), send(c, a, 100_000)}, ""},
		{"multi-send charges the fee on each output", 100, []sdk.Msg{multiSend(a, out(b, 50_050), out(b, 49_950)), send(b, c, 98_999)}, ""},
		{"multi-send output above what is left after the fee", 100, []sdk.Msg{multiSend(a, out(b, 50_050), out(b, 49_950)), send(b, c, 99_000)}, "needs 99000uxion"},
		{"send funds a later multi-send", 0, []sdk.Msg{send(a, b, 100_000), multiSend(b, out(a, 40_000), out(c, 60_000))}, ""},
		{"an address in upper case is the same account", 0, []sdk.Msg{
			&xiontypes.MsgSend{FromAddress: a.String(), ToAddress: strings.ToUpper(b.String()), Amount: uxion(100_000)},
			send(b, c, 100_000),
		}, ""},
		{"an unchecked message may have paid the sender", 0, []sdk.Msg{unknown, send(b, c, 100_000)}, ""},
		{"an unchecked message after the send changes nothing", 0, []sdk.Msg{send(b, c, 100_000), unknown}, "needs 100000uxion"},
	} {
		for _, checkTx := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/checkTx=%t", tc.name, checkTx), func(t *testing.T) {
				s := newPrecheckState()
				s.spendable[a.String()] = uxion(100_000)
				s.percentage = tc.percentage
				decorator, ctx := newBypassDecorator(t, &types.Params{
					BypassMinFeeMsgTypes:            append([]string{sdk.MsgTypeURL(unknown)}, types.DefaultBypassMinFeeMsgTypes...),
					MaxTotalBypassMinFeeMsgGasUsage: types.DefaultmaxTotalBypassMinFeeMsgGasUsage,
				})
				called := false
				_, err := decorator.WithBypassPrecheck(s.keepers()).AnteHandle(ctx.WithIsCheckTx(checkTx), mockFeeTx{gas: 200_000, msgs: tc.msgs}, false,
					func(ctx sdk.Context, _ sdk.Tx, _ bool) (sdk.Context, error) {
						called = true
						return ctx, nil
					})
				if tc.reason == "" {
					require.NoError(t, err)
					require.True(t, called)
					return
				}
				require.ErrorIs(t, err, sdkerrors.ErrInsufficientFee)
				require.ErrorContains(t, err, tc.reason)
				require.False(t, called, "next handler must not run")
			})
		}
	}
}

func TestBypassPrecheckKeepersValidate(t *testing.T) {
	s := newPrecheckState()
	require.NoError(t, s.keepers().Validate())

	for name, clear := range map[string]func(*ante.BypassPrecheckKeepers){
		"bank":     func(k *ante.BypassPrecheckKeepers) { k.Bank = nil },
		"authz":    func(k *ante.BypassPrecheckKeepers) { k.Authz = nil },
		"feegrant": func(k *ante.BypassPrecheckKeepers) { k.Feegrant = nil },
		"xion":     func(k *ante.BypassPrecheckKeepers) { k.Xion = nil },
		"jwk":      func(k *ante.BypassPrecheckKeepers) { k.Jwk = nil },
	} {
		k := s.keepers()
		clear(&k)
		require.ErrorContains(t, k.Validate(), name, "missing %s keeper must be reported", name)
	}
}
