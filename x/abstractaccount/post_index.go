package abstractaccount

import (
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/x/authz"

	"github.com/burnt-labs/xion/x/abstractaccount/keeper"
)

// maxIndexExecDepth is how many levels of nested authz.MsgExec the index
// decorator looks into for account contract calls.
const maxIndexExecDepth = 3

// IndexReconcileDecorator keeps the authenticator index in step with the
// account contracts: after a successful transaction it reconciles every
// abstract account whose contract the transaction executed or migrated.
type IndexReconcileDecorator struct {
	aak keeper.Keeper
}

func NewIndexReconcileDecorator(aak keeper.Keeper) IndexReconcileDecorator {
	return IndexReconcileDecorator{aak}
}

// PostHandle reconciles on the transaction's gas meter. A reconcile error is
// logged and does not fail the transaction; running out of gas does.
func (d IndexReconcileDecorator) PostHandle(
	ctx sdk.Context, tx sdk.Tx, simulate, success bool, next sdk.PostHandler,
) (sdk.Context, error) {
	if success {
		for _, account := range touchedContracts(tx.GetMsgs(), 0, map[string]struct{}{}, nil) {
			if !d.aak.IsAbstractAccount(ctx, account) {
				continue
			}
			if err := d.aak.ReconcileAccountIndex(ctx, account); err != nil {
				d.aak.Logger(ctx).Error("reconciling the authenticator index",
					"account", account.String(), "error", err.Error())
			}
		}
	}
	return next(ctx, tx, simulate, success)
}

// touchedContracts collects, in first-seen order and without repeats, the
// contract of every MsgExecuteContract and MsgMigrateContract in msgs and in
// authz.MsgExec wrappers up to maxIndexExecDepth deep.
func touchedContracts(msgs []sdk.Msg, depth int, seen map[string]struct{}, out []sdk.AccAddress) []sdk.AccAddress {
	for _, msg := range msgs {
		var contract string
		switch m := msg.(type) {
		case *wasmtypes.MsgExecuteContract:
			contract = m.Contract
		case *wasmtypes.MsgMigrateContract:
			contract = m.Contract
		case *authz.MsgExec:
			if depth >= maxIndexExecDepth {
				continue
			}
			inner, err := m.GetMessages()
			if err != nil {
				continue
			}
			out = touchedContracts(inner, depth+1, seen, out)
			continue
		default:
			continue
		}
		address, err := sdk.AccAddressFromBech32(contract)
		if err != nil {
			continue
		}
		if _, ok := seen[string(address)]; ok {
			continue
		}
		seen[string(address)] = struct{}{}
		out = append(out, address)
	}
	return out
}
