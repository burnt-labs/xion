package keeper

import (
	"bytes"

	abci "github.com/cometbft/cometbft/abci/types"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

func (k Keeper) InitGenesis(ctx sdk.Context, gs *types.GenesisState) []abci.ValidatorUpdate {
	if err := k.SetParams(ctx, gs.Params); err != nil {
		panic(err)
	}

	k.SetNextAccountID(ctx, gs.NextAccountId)
	for _, entry := range gs.AccountAddresses {
		sender, err := sdk.AccAddressFromBech32(entry.Sender)
		if err != nil {
			panic(err)
		}
		address, err := sdk.AccAddressFromBech32(entry.Address)
		if err != nil {
			panic(err)
		}
		if !k.IsAbstractAccount(ctx, address) {
			panic(types.ErrInvalidAccountAddressRegistry.Wrapf("genesis account address %s", entry.Address))
		}
		predicted, err := k.PredictAccountAddress(ctx, sender, entry.Salt)
		if err != nil {
			panic(err)
		}
		if !bytes.Equal(address, predicted) && !k.derivesFromInitCodeChecksum(ctx, sender, entry.Salt, address) {
			panic(types.ErrInvalidAccountAddressRegistry.Wrapf(
				"genesis account address %s does not match derived address %s",
				entry.Address,
				predicted.String(),
			))
		}
		if !k.vk.HasContractInfo(ctx, address) {
			panic(types.ErrInvalidAccountAddressRegistry.Wrapf(
				"genesis account address %s has no Wasm contract",
				entry.Address,
			))
		}
		k.SetAccountAddress(ctx, sender, entry.Salt, address)
	}

	k.initClassicalGenesis(ctx, gs)
	for _, entry := range gs.AccountKeys {
		if err := k.SetAccountKeys(ctx, entry); err != nil {
			panic(err)
		}
	}

	// The authenticator index is derived from the accounts' contracts and is
	// not part of the genesis state: it is rebuilt from the imported accounts.
	k.StartAuthenticatorIndexBackfill(ctx)

	return []abci.ValidatorUpdate{}
}

// initClassicalGenesis writes the classical policy, the guardian set and the
// pending approvals. An unset policy or guardian set takes the default.
func (k Keeper) initClassicalGenesis(ctx sdk.Context, gs *types.GenesisState) {
	policy := types.DefaultClassicalPolicy()
	if gs.ClassicalPolicy != nil {
		policy = *gs.ClassicalPolicy
	}
	if err := k.SetClassicalPolicy(ctx, policy); err != nil {
		panic(err)
	}

	guardians := types.EmptyGuardianSet()
	if gs.GuardianSet != nil {
		guardians = *gs.GuardianSet
	}
	if err := k.SetGuardianSet(ctx, guardians); err != nil {
		panic(err)
	}

	for _, approval := range gs.GuardianApprovals {
		if !guardians.Contains(approval.Guardian) {
			panic(types.ErrNotGuardian.Wrapf("genesis approval from %s", approval.Guardian))
		}
		k.SetGuardianApproval(ctx, approval)
	}
}

func (k Keeper) ExportGenesis(ctx sdk.Context) *types.GenesisState {
	params, err := k.GetParams(ctx)
	if err != nil {
		panic(err)
	}

	var accountAddresses []*types.AccountAddress
	if err := k.IterateAccountAddresses(ctx, func(sender sdk.AccAddress, salt []byte, address sdk.AccAddress) bool {
		accountAddresses = append(accountAddresses, &types.AccountAddress{
			Sender:  sender.String(),
			Salt:    salt,
			Address: address.String(),
		})
		return false
	}); err != nil {
		panic(err)
	}

	policy := k.GetClassicalPolicy(ctx)
	guardians := k.GetGuardianSet(ctx)

	var accountKeys []types.AccountKeys
	k.IterateAccountKeys(ctx, func(keys types.AccountKeys) bool {
		accountKeys = append(accountKeys, keys)
		return false
	})

	return &types.GenesisState{
		Params:            params,
		NextAccountId:     k.GetNextAccountID(ctx),
		AccountAddresses:  accountAddresses,
		ClassicalPolicy:   &policy,
		GuardianSet:       &guardians,
		GuardianApprovals: k.GetGuardianApprovals(ctx),
		AccountKeys:       accountKeys,
	}
}
