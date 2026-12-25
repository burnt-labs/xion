package ante

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	tmstrings "github.com/cometbft/cometbft/libs/strings"

	errorsmod "cosmossdk.io/errors"
	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	"github.com/cosmos/cosmos-sdk/x/authz"
	"github.com/cosmos/cosmos-sdk/x/feegrant"

	"github.com/burnt-labs/xion/x/globalfee/keeper"
	"github.com/burnt-labs/xion/x/globalfee/types"
	jwktypes "github.com/burnt-labs/xion/x/jwk/types"
	xionkeeper "github.com/burnt-labs/xion/x/xion/keeper"
	xiontypes "github.com/burnt-labs/xion/x/xion/types"
)

// FeeWithBypassDecorator checks if the transaction's fee is at least as large
// as the local validator's minimum gasFee (defined in validator config) and global fee, and the fee denom should be in the global fees' denoms.
//
// If fee is too low, decorator returns error and tx is rejected from mempool.
// Note this only applies when ctx.CheckTx = true. If fee is high enough or not
// CheckTx, then call next AnteHandler.
//
// CONTRACT: Tx must implement FeeTx to use FeeDecorator
// If the tx msg type is one of the bypass msg types, the tx is valid even if the min fee is lower than normally required.
// If the bypass tx still carries fees, the fee denom should be the same as global fee required.

var _ sdk.AnteDecorator = FeeDecorator{}

type FeeDecorator struct {
	Keeper                 *keeper.Keeper
	StakingKeeperBondDenom func(sdk.Context) string
	// Precheck, when set, rejects zero-fee bypass transactions whose messages
	// cannot succeed. The app always sets it (see app/ante.go).
	Precheck *BypassPrecheckKeepers
}

func NewFeeDecorator(k *keeper.Keeper, stakingKeeperDenom func(sdk.Context) string) FeeDecorator {
	return FeeDecorator{
		Keeper:                 k,
		StakingKeeperBondDenom: stakingKeeperDenom,
	}
}

// WithBypassPrecheck returns a copy of the decorator that checks every
// zero-fee bypass message against current state before admitting the tx.
func (mfd FeeDecorator) WithBypassPrecheck(keepers BypassPrecheckKeepers) FeeDecorator {
	mfd.Precheck = &keepers
	return mfd
}

// AnteHandle implements the AnteDecorator interface
func (mfd FeeDecorator) AnteHandle(ctx sdk.Context, tx sdk.Tx, simulate bool, next sdk.AnteHandler) (newCtx sdk.Context, err error) {
	feeTx, ok := tx.(sdk.FeeTx)
	if !ok {
		return ctx, errorsmod.Wrap(sdkerrors.ErrTxDecode, "Tx must implement the sdk.FeeTx interface")
	}

	// Do not check minimum-gas-prices and global fees during simulations
	if simulate {
		return next(ctx, tx, simulate)
	}

	// Handle bypass messages with gas limit validation
	if mfd.ContainsOnlyBypassMinFeeMsgs(ctx, feeTx.GetMsgs()) {
		// Enforce MaxTotalBypassMinFeeMsgGasUsage limit for bypass messages
		gasLimit := feeTx.GetGas()
		maxBypassGas := mfd.GetMaxTotalBypassMinFeeMsgGasUsage(ctx)
		if gasLimit > maxBypassGas {
			return ctx, errorsmod.Wrapf(
				sdkerrors.ErrInsufficientFee,
				"bypass messages cannot use more than %d gas, but got %d",
				maxBypassGas,
				gasLimit,
			)
		}

		// Validate fee denominations for bypass messages if fees are provided
		feeCoins := feeTx.GetFee()
		if !feeCoins.IsZero() {
			// Get allowed global fee denominations
			globalFees, err := mfd.GetGlobalFee(ctx)
			if err != nil {
				return ctx, err
			}

			// Only validate fee denominations if global fees are configured
			// If global fees are empty/default, allow any fee denomination for bypass messages
			if !globalFees.IsZero() {
				// Check if all fee denominations are allowed
				for _, feeCoin := range feeCoins {
					found := false
					for _, globalFee := range globalFees {
						if feeCoin.Denom == globalFee.Denom {
							found = true
							break
						}
					}
					if !found {
						return ctx, errorsmod.Wrapf(
							sdkerrors.ErrInvalidCoins,
							"fee denom %s is not allowed for bypass messages; allowed denoms: %s",
							feeCoin.Denom,
							globalFees,
						)
					}
				}
			}
		}

		// A zero-fee bypass tx is included in a block at no cost, so it must not
		// carry a message that is certain to fail. A tx that pays a fee skips this.
		if feeCoins.IsZero() && mfd.Precheck != nil {
			if err := mfd.Precheck.check(ctx, feeTx.GetMsgs()); err != nil {
				return ctx, errorsmod.Wrapf(sdkerrors.ErrInsufficientFee, "zero-fee bypass message would fail: %s", err)
			}
		}

		// When the bypass tx provides zero fees and the validator has a non-zero
		// local min-gas-price configured, clear it so downstream ante decorators
		// do not reject true zero-fee bypass transactions (e.g. IBC relayer packets).
		// The guard avoids unnecessarily replacing an already-empty fee context,
		// which would otherwise corrupt mint inflation accounting on nodes that run
		// with no local minimum configured.
		if feeCoins.IsZero() && !ctx.MinGasPrices().IsZero() {
			return next(ctx.WithMinGasPrices(sdk.DecCoins{}), tx, simulate)
		}
		return next(ctx, tx, simulate)
	}

	// Get the required fees, as per xion specification max(network_fees, local_validator_fees)
	feeRequired, err := mfd.GetTxFeeRequired(ctx, feeTx)
	if err != nil {
		return ctx, err
	}

	return next(ctx.WithMinGasPrices(feeRequired), tx, simulate)
}

// GetTxFeeRequired returns the required fees for the given FeeTx.
// In CheckTx it returns the combined requirements of the local min gas prices
// and the global fee; otherwise it returns the global fee alone. The caller
// passes the result on as the context's min gas prices, which the SDK's default
// fee checker reads only in CheckTx, so the fee is enforced in CheckTx only.
func (mfd FeeDecorator) GetTxFeeRequired(ctx sdk.Context, tx sdk.FeeTx) (sdk.DecCoins, error) {
	// Get required global fee min gas prices
	// Note that it should never be empty since its default value is set to coin={"StakingBondDenom", 0}
	globalFees, err := mfd.GetGlobalFee(ctx)
	if err != nil {
		return sdk.DecCoins{}, err
	}

	// Outside CheckTx, return the global fee alone. The SDK's default fee
	// checker does not read min gas prices there, so the global fee is not
	// enforced in DeliverTx.
	if !ctx.IsCheckTx() {
		return globalFees, nil
	}

	// In CheckTx mode, the local and global fee min gas prices are combined
	// to form the tx fee requirements

	// Get local minimum-gas-prices
	localFees := GetMinGasPrice(ctx)
	feeRequired := MaxCoins(localFees, globalFees)

	ctx.Logger().Debug("debugging globalfee",
		"fee required", feeRequired,
		"tx", tx,
		"min gas prices", ctx.MinGasPrices(),
		"global fees", globalFees,
		"local fees", localFees,
	)

	return feeRequired, nil
}

// GetGlobalFee returns the global fees for a given fee tx's gas
// (might also return 0denom if globalMinGasPrice is 0)
// sorted in ascending order.
func (mfd FeeDecorator) GetGlobalFee(ctx sdk.Context) (sdk.DecCoins, error) {
	params, err := mfd.Keeper.GetParams(ctx)
	if err != nil {
		return nil, err
	}
	globalMinGasPrices := params.MinimumGasPrices

	// global fee is empty set, set global fee to 0uxion
	if len(globalMinGasPrices) == 0 {
		globalMinGasPrices, err = mfd.DefaultZeroGlobalFee(ctx)
		if err != nil {
			return sdk.DecCoins{}, err
		}
	}

	return globalMinGasPrices.Sort(), nil
}

// DefaultZeroGlobalFee returns a zero coin with the staking module bond denom
func (mfd FeeDecorator) DefaultZeroGlobalFee(ctx sdk.Context) ([]sdk.DecCoin, error) {
	bondDenom := mfd.getBondDenom(ctx)
	if bondDenom == "" {
		return nil, errors.New("empty staking bond denomination")
	}

	return []sdk.DecCoin{sdk.NewDecCoinFromDec(bondDenom, math.LegacyNewDec(0))}, nil
}

func (mfd FeeDecorator) getBondDenom(ctx sdk.Context) (bondDenom string) {
	return mfd.StakingKeeperBondDenom(ctx)
}

func (mfd FeeDecorator) ContainsOnlyBypassMinFeeMsgs(ctx sdk.Context, msgs []sdk.Msg) bool {
	bypassMsgTypes := mfd.GetBypassMsgTypes(ctx)
	for _, msg := range msgs {
		if tmstrings.StringInSlice(sdk.MsgTypeURL(msg), bypassMsgTypes) {
			continue
		}
		return false
	}

	return true
}

func (mfd FeeDecorator) GetBypassMsgTypes(ctx sdk.Context) []string {
	params, err := mfd.Keeper.GetParams(ctx)
	if err != nil {
		return nil
	}
	return params.BypassMinFeeMsgTypes
}

func (mfd FeeDecorator) GetMaxTotalBypassMinFeeMsgGasUsage(ctx sdk.Context) uint64 {
	params, err := mfd.Keeper.GetParams(ctx)
	if err != nil {
		return types.DefaultmaxTotalBypassMinFeeMsgGasUsage
	}
	return params.MaxTotalBypassMinFeeMsgGasUsage
}

// GetMinGasPrice returns a nodes's local minimum gas prices
// fees given a gas limit
func GetMinGasPrice(ctx sdk.Context) sdk.DecCoins {
	minGasPrices := ctx.MinGasPrices()
	// special case: if minGasPrices=[], requiredFees=[]
	if minGasPrices.IsZero() {
		return sdk.DecCoins{}
	}

	return minGasPrices.Sort()
}

// BypassPrecheckKeepers are the read-only lookups that decide whether a
// zero-fee bypass message can succeed. Every field is required.
type BypassPrecheckKeepers struct {
	Bank     BypassBankKeeper
	Authz    BypassAuthzKeeper
	Feegrant BypassFeegrantKeeper
	Xion     BypassXionKeeper
	Jwk      BypassJwkKeeper
}

// Validate reports the first missing keeper.
func (k BypassPrecheckKeepers) Validate() error {
	switch {
	case k.Bank == nil:
		return errors.New("bypass pre-check needs the bank keeper")
	case k.Authz == nil:
		return errors.New("bypass pre-check needs the authz keeper")
	case k.Feegrant == nil:
		return errors.New("bypass pre-check needs the feegrant keeper")
	case k.Xion == nil:
		return errors.New("bypass pre-check needs the xion keeper")
	case k.Jwk == nil:
		return errors.New("bypass pre-check needs the jwk keeper")
	}
	return nil
}

// check runs, without writing state, the checks each bypass message's handler
// would fail on. Messages run in order, so a send may spend what an earlier
// message paid to its sender, less the platform fee. Bypass types it does not
// know pass through unchecked; they may move funds, so sends after one skip the
// balance check.
func (k BypassPrecheckKeepers) check(ctx sdk.Context, msgs []sdk.Msg) error {
	type balanceKey struct{ addr, denom string }
	var (
		// Keyed by address bytes: one account can be written as different strings.
		spendable = map[balanceKey]math.Int{} // before the tx, read once
		received  = map[string]sdk.Coins{}
		spent     = map[string]sdk.Coins{}

		removed      = map[string]bool{}
		minimums     sdk.Coins
		minLoaded    bool
		percentage   math.Int
		pctLoaded    bool
		uncheckedMsg bool
	)

	meetsMinimum := func(i int, amt sdk.Coins) error {
		if !minLoaded {
			mins, err := k.Xion.GetPlatformMinimums(ctx)
			if err != nil {
				return fmt.Errorf("message %d: reading platform minimums: %w", i, err)
			}
			minimums, minLoaded = mins, true
		}
		if !xionkeeper.MeetsConfiguredMinimums(amt, minimums) {
			return fmt.Errorf("message %d: amount %s does not meet the platform minimum %s", i, amt, minimums)
		}
		return nil
	}

	canSend := func(i int, from string, amt sdk.Coins) error {
		if _, err := sdk.AccAddressFromBech32(from); err != nil {
			return fmt.Errorf("message %d: invalid sender: %w", i, err)
		}
		if !amt.IsValid() {
			return fmt.Errorf("message %d: invalid amount %s", i, amt)
		}
		if err := k.Bank.IsSendEnabledCoins(ctx, amt...); err != nil {
			return fmt.Errorf("message %d: %w", i, err)
		}
		return nil
	}

	// debit fails when the sender cannot cover amt at this point in the tx.
	debit := func(i int, from string, amt sdk.Coins) error {
		if uncheckedMsg {
			return nil
		}
		addr := sdk.MustAccAddressFromBech32(from) // parsed in canSend
		acc := string(addr)
		for _, need := range amt {
			key := balanceKey{acc, need.Denom}
			if _, ok := spendable[key]; !ok {
				spendable[key] = k.Bank.SpendableCoin(ctx, addr, need.Denom).Amount
			}
			have := spendable[key].Add(received[acc].AmountOf(need.Denom)).Sub(spent[acc].AmountOf(need.Denom))
			if have.LT(need.Amount) {
				return fmt.Errorf("message %d: %s has %s%s spendable, needs %s", i, from, have, need.Denom, need)
			}
		}
		spent[acc] = spent[acc].Add(amt...)
		return nil
	}

	// credit records what a send pays its recipient once the platform fee is taken.
	credit := func(i int, to string, amt sdk.Coins) {
		if i == len(msgs)-1 {
			return // no later message can spend it, so save the store read
		}
		if !pctLoaded {
			percentage, pctLoaded = k.Xion.GetPlatformPercentage(ctx), true
		}
		acc := string(sdk.MustAccAddressFromBech32(to)) // parsed in canReceive
		received[acc] = received[acc].Add(amt.Sub(xionkeeper.GetPlatformCoins(amt, percentage)...)...)
	}

	canReceive := func(i int, to string) error {
		addr, err := sdk.AccAddressFromBech32(to)
		if err != nil {
			return fmt.Errorf("message %d: invalid recipient: %w", i, err)
		}
		if k.Bank.BlockedAddr(addr) {
			return fmt.Errorf("message %d: %s is not allowed to receive funds", i, to)
		}
		return nil
	}

	// once fails when an earlier message in the tx already removes the same entry.
	once := func(i int, key, what string) error {
		if removed[key] {
			return fmt.Errorf("message %d: removes the same %s more than once", i, what)
		}
		removed[key] = true
		return nil
	}

	for i, msg := range msgs {
		switch m := msg.(type) {
		case *xiontypes.MsgSend:
			if err := canSend(i, m.FromAddress, m.Amount); err != nil {
				return err
			}
			if err := canReceive(i, m.ToAddress); err != nil {
				return err
			}
			if err := meetsMinimum(i, m.Amount); err != nil {
				return err
			}
			if err := debit(i, m.FromAddress, m.Amount); err != nil {
				return err
			}
			credit(i, m.ToAddress, m.Amount)

		case *xiontypes.MsgMultiSend:
			if len(m.Inputs) != 1 {
				return fmt.Errorf("message %d: multi-send needs exactly one input, got %d", i, len(m.Inputs))
			}
			in := m.Inputs[0]
			if err := canSend(i, in.Address, in.Coins); err != nil {
				return err
			}
			for _, out := range m.Outputs {
				if err := canReceive(i, out.Address); err != nil {
					return err
				}
			}
			if err := meetsMinimum(i, in.Coins); err != nil {
				return err
			}
			if err := debit(i, in.Address, in.Coins); err != nil {
				return err
			}
			for _, out := range m.Outputs {
				credit(i, out.Address, out.Coins)
			}

		case *authz.MsgRevoke:
			granter, grantee, err := grantPair(m.Granter, m.Grantee)
			if err != nil {
				return fmt.Errorf("message %d: %w", i, err)
			}
			if err := once(i, "authz/"+m.Granter+"/"+m.Grantee+"/"+m.MsgTypeUrl, "authorization"); err != nil {
				return err
			}
			if auth, _ := k.Authz.GetAuthorization(ctx, grantee, granter, m.MsgTypeUrl); auth == nil {
				return fmt.Errorf("message %d: no authorization for %s from %s to %s", i, m.MsgTypeUrl, m.Granter, m.Grantee)
			}

		case *feegrant.MsgRevokeAllowance:
			if m.Granter == m.Grantee {
				return fmt.Errorf("message %d: granter and grantee are the same address", i)
			}
			granter, grantee, err := grantPair(m.Granter, m.Grantee)
			if err != nil {
				return fmt.Errorf("message %d: %w", i, err)
			}
			if err := once(i, "feegrant/"+m.Granter+"/"+m.Grantee, "fee allowance"); err != nil {
				return err
			}
			if _, err := k.Feegrant.GetAllowance(ctx, granter, grantee); err != nil {
				return fmt.Errorf("message %d: no fee allowance from %s to %s", i, m.Granter, m.Grantee)
			}

		case *jwktypes.MsgDeleteAudience:
			if err := once(i, "aud/"+m.Aud, "audience"); err != nil {
				return err
			}
			aud, found := k.Jwk.GetAudience(ctx, m.Aud)
			if !found {
				return fmt.Errorf("message %d: audience %q does not exist", i, m.Aud)
			}
			if aud.Admin != m.Admin {
				return fmt.Errorf("message %d: %s is not the audience admin", i, m.Admin)
			}
			// Deleting an audience also deletes its claim.
			audHash := sha256.Sum256([]byte(m.Aud))
			removed["claim/"+hex.EncodeToString(audHash[:])] = true

		case *jwktypes.MsgDeleteAudienceClaim:
			if err := once(i, "claim/"+hex.EncodeToString(m.AudHash), "audience claim"); err != nil {
				return err
			}
			claim, found := k.Jwk.GetAudienceClaim(ctx, m.AudHash)
			if !found {
				return fmt.Errorf("message %d: audience claim %X does not exist", i, m.AudHash)
			}
			if claim.Signer != m.Admin {
				return fmt.Errorf("message %d: %s is not the claim signer", i, m.Admin)
			}

		default:
			uncheckedMsg = true
		}
	}

	return nil
}

func grantPair(granterStr, granteeStr string) (granter, grantee sdk.AccAddress, err error) {
	if granter, err = sdk.AccAddressFromBech32(granterStr); err != nil {
		return nil, nil, fmt.Errorf("invalid granter: %w", err)
	}
	if grantee, err = sdk.AccAddressFromBech32(granteeStr); err != nil {
		return nil, nil, fmt.Errorf("invalid grantee: %w", err)
	}
	return granter, grantee, nil
}
