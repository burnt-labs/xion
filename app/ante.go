package app

import (
	wasmkeeper "github.com/CosmWasm/wasmd/x/wasm/keeper"
	wasmTypes "github.com/CosmWasm/wasmd/x/wasm/types"

	ibcante "github.com/cosmos/ibc-go/v11/modules/core/ante"
	"github.com/cosmos/ibc-go/v11/modules/core/keeper"

	corestoretypes "cosmossdk.io/core/store"
	errorsmod "cosmossdk.io/errors"

	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	"github.com/cosmos/cosmos-sdk/x/auth/ante"
	"github.com/cosmos/cosmos-sdk/x/auth/posthandler"
	stakingkeeper "github.com/cosmos/cosmos-sdk/x/staking/keeper"

	"github.com/burnt-labs/xion/x/abstractaccount"
	aakeeper "github.com/burnt-labs/xion/x/abstractaccount/keeper"
	globalfeeante "github.com/burnt-labs/xion/x/globalfee/ante"
	globalfeekeeper "github.com/burnt-labs/xion/x/globalfee/keeper"
)

// HandlerOptions extend the SDK's AnteHandler options by requiring the IBC
// channel keeper.
type HandlerOptions struct {
	ante.HandlerOptions

	IBCKeeper             *keeper.Keeper
	NodeConfig            *wasmTypes.NodeConfig
	TXCounterStoreService corestoretypes.KVStoreService
	GlobalFeeKeeper       *globalfeekeeper.Keeper
	StakingKeeper         *stakingkeeper.Keeper
	AbstractAccountKeeper aakeeper.Keeper
	// BypassPrecheck holds the lookups the globalfee decorator uses to reject
	// zero-fee bypass transactions whose messages cannot succeed.
	BypassPrecheck globalfeeante.BypassPrecheckKeepers
	// AbstractAccountObserver, when set, sees every abstract-account tx
	// after the account contract's before_tx call. It cannot change the
	// tx's result.
	AbstractAccountObserver abstractaccount.TxObserver
}

func NewAnteHandler(options HandlerOptions) (sdk.AnteHandler, error) {
	if options.AccountKeeper == nil {
		return nil, errorsmod.Wrap(sdkerrors.ErrLogic, "account keeper is required for AnteHandler")
	}
	if options.BankKeeper == nil {
		return nil, errorsmod.Wrap(sdkerrors.ErrLogic, "bank keeper is required for AnteHandler")
	}
	if options.StakingKeeper == nil {
		return nil, errorsmod.Wrap(sdkerrors.ErrLogic, "stakin keeper is required for AnteHandler")
	}
	if options.SignModeHandler == nil {
		return nil, errorsmod.Wrap(sdkerrors.ErrLogic, "sign mode handler is required for ante builder")
	}
	if options.NodeConfig == nil {
		return nil, errorsmod.Wrap(sdkerrors.ErrLogic, "wasm config is required for ante builder")
	}
	if options.GlobalFeeKeeper == nil {
		return nil, errorsmod.Wrap(sdkerrors.ErrLogic, "globalfee keeper is required for AnteHandler")
	}
	if options.TXCounterStoreService == nil {
		return nil, errorsmod.Wrap(sdkerrors.ErrLogic, "wasm store service is required for ante builder")
	}
	if err := options.BypassPrecheck.Validate(); err != nil {
		return nil, errorsmod.Wrap(sdkerrors.ErrLogic, err.Error())
	}

	var beforeTxOptions []abstractaccount.BeforeTxOption
	if options.AbstractAccountObserver != nil {
		beforeTxOptions = append(beforeTxOptions, abstractaccount.WithTxObserver(options.AbstractAccountObserver))
	}

	anteDecorators := []sdk.AnteDecorator{
		ante.NewSetUpContextDecorator(), // outermost AnteDecorator. SetUpContext must be called first
		wasmkeeper.NewLimitSimulationGasDecorator(options.NodeConfig.SimulationGasLimit), // after setup context to enforce limits early
		wasmkeeper.NewCountTXDecorator(options.TXCounterStoreService),
		ante.NewExtensionOptionsDecorator(options.ExtensionOptionChecker),
		// this changes the minGasFees,
		// and must occur before gas fee checks
		globalfeeante.NewFeeDecorator(options.GlobalFeeKeeper, func(context sdk.Context) string {
			bondDenom, err := options.StakingKeeper.BondDenom(context)
			if err != nil {
				panic(err)
			}
			return bondDenom
		}).WithBypassPrecheck(options.BypassPrecheck),

		// validation checks
		ante.NewValidateBasicDecorator(),
		// Validate MsgMigrateContract for AbstractAccounts against AllowedCodeIDs
		abstractaccount.NewMigrateValidationDecorator(
			options.AbstractAccountKeeper,
			options.AccountKeeper,
		),
		ante.NewTxTimeoutHeightDecorator(),
		ante.NewValidateMemoDecorator(options.AccountKeeper),
		ante.NewConsumeGasForTxSizeDecorator(options.AccountKeeper),
		ante.NewDeductFeeDecorator(
			options.AccountKeeper,
			options.BankKeeper,
			options.FeegrantKeeper,
			options.TxFeeChecker,
		),
		// SetPubKeyDecorator must be called before all signature verification decorators.
		// It also accepts a signer's registered account key as the attached key.
		abstractaccount.NewSetPubKeyDecorator(options.AbstractAccountKeeper, options.AccountKeeper),
		ante.NewValidateSigCountDecorator(options.AccountKeeper),
		// replaces the default NewSigGasConsumeDecorator to price registered account keys
		abstractaccount.NewSigGasConsumeDecorator(options.AbstractAccountKeeper, options.AccountKeeper, options.SigGasConsumer),
		// BeforeTxDecorator replaces the default NewSigVerificationDecorator
		abstractaccount.NewBeforeTxDecorator(
			options.AbstractAccountKeeper,
			options.AccountKeeper,
			options.SignModeHandler,
			beforeTxOptions...,
		),
		ante.NewIncrementSequenceDecorator(options.AccountKeeper),
		ibcante.NewRedundantRelayDecorator(options.IBCKeeper),
	}

	return sdk.ChainAnteDecorators(anteDecorators...), nil
}

type PostHandlerOptions struct {
	posthandler.HandlerOptions

	AccountKeeper         ante.AccountKeeper
	AbstractAccountKeeper aakeeper.Keeper
}

func NewPostHandler(options PostHandlerOptions) (sdk.PostHandler, error) {
	if options.AccountKeeper == nil {
		return nil, sdkerrors.ErrLogic.Wrap("account keeper is required for AnteHandler")
	}

	postDecorators := []sdk.PostDecorator{
		abstractaccount.NewIndexReconcileDecorator(options.AbstractAccountKeeper),
		abstractaccount.NewAfterTxDecorator(options.AbstractAccountKeeper),
	}

	return sdk.ChainPostDecorators(postDecorators...), nil
}
