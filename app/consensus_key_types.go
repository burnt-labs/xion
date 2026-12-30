package app

import (
	"context"
	"slices"

	"google.golang.org/grpc"

	errorsmod "cosmossdk.io/errors"

	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	"github.com/cosmos/cosmos-sdk/x/consensus"
	consensusparamkeeper "github.com/cosmos/cosmos-sdk/x/consensus/keeper"
	consensustypes "github.com/cosmos/cosmos-sdk/x/consensus/types"
	slashingkeeper "github.com/cosmos/cosmos-sdk/x/slashing/keeper"
	stakingkeeper "github.com/cosmos/cosmos-sdk/x/staking/keeper"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
)

// keyTypeGuardMsgServer refuses a consensus params update that removes a
// validator key type while a validator that can still return to the validator
// set holds a key of that type, or is rotating to one. CometBFT checks every
// validator update with voting power against the allowed key types and halts
// the chain when one fails; validators already in the set are not re-checked,
// so the failure would only surface at that validator's next power change.
//
// Tombstoned validators are ignored: they can never rejoin the set. Jailed
// validators count, because unjailing emits a power update for their key.
type keyTypeGuardMsgServer struct {
	consensustypes.MsgServer
	params   consensusparamkeeper.Keeper
	staking  *stakingkeeper.Keeper
	slashing slashingkeeper.Keeper
}

var _ consensustypes.MsgServer = keyTypeGuardMsgServer{}

func (s keyTypeGuardMsgServer) UpdateParams(ctx context.Context, msg *consensustypes.MsgUpdateParams) (*consensustypes.MsgUpdateParamsResponse, error) {
	// A message without validator params is rejected by the keeper.
	if msg.Validator != nil {
		if err := s.checkRemovedKeyTypes(ctx, msg.Validator.PubKeyTypes); err != nil {
			return nil, err
		}
	}
	return s.MsgServer.UpdateParams(ctx, msg)
}

// checkRemovedKeyTypes returns an error if a key type allowed today and absent
// from next is still held, or about to be held, by a validator that is not
// tombstoned.
func (s keyTypeGuardMsgServer) checkRemovedKeyTypes(ctx context.Context, next []string) error {
	current, err := s.params.ParamsStore.Get(ctx)
	if err != nil {
		return err
	}
	if current.Validator == nil {
		return nil
	}

	var removed []string
	for _, t := range current.Validator.PubKeyTypes {
		if !slices.Contains(next, t) {
			removed = append(removed, t)
		}
	}
	if len(removed) == 0 {
		return nil
	}

	// A rotation is recorded on the validator only at its apply height, but
	// its new key is announced to CometBFT as soon as it is queued.
	pending, err := s.staking.PendingConsKeyRotations(ctx)
	if err != nil {
		return err
	}

	var inUse error
	err = s.staking.IterateValidators(ctx, func(_ int64, v stakingtypes.ValidatorI) bool {
		pk, err := v.ConsPubKey()
		if err != nil {
			inUse = err
			return true
		}
		if s.slashing.IsTombstoned(ctx, sdk.ConsAddress(pk.Address())) {
			return false
		}
		keys := []cryptotypes.PubKey{pk}
		valAddr, err := s.staking.ValidatorAddressCodec().StringToBytes(v.GetOperator())
		if err != nil {
			inUse = err
			return true
		}
		if rotation, ok := pending[string(valAddr)]; ok {
			keys = append(keys, rotation.NewPubKey)
		}
		for _, k := range keys {
			if slices.Contains(removed, k.Type()) {
				inUse = errorsmod.Wrapf(sdkerrors.ErrInvalidRequest,
					"validator %s still uses consensus key type %s", v.GetOperator(), k.Type())
				return true
			}
		}
		return false
	})
	if err != nil {
		return err
	}
	return inUse
}

// consensusModule is x/consensus's AppModule with the key-type guard in front
// of its message server.
type consensusModule struct {
	consensus.AppModule
	server consensustypes.MsgServer
	keeper consensusparamkeeper.Keeper
}

func newConsensusModule(k consensusparamkeeper.Keeper, sk *stakingkeeper.Keeper, slk slashingkeeper.Keeper, m consensus.AppModule) consensusModule {
	return consensusModule{
		AppModule: m,
		server:    keyTypeGuardMsgServer{MsgServer: k, params: k, staking: sk, slashing: slk},
		keeper:    k,
	}
}

// RegisterServices replaces consensus.AppModule.RegisterServices, registering
// the guarded message server instead of the bare keeper.
func (m consensusModule) RegisterServices(registrar grpc.ServiceRegistrar) error {
	consensustypes.RegisterMsgServer(registrar, m.server)
	consensustypes.RegisterQueryServer(registrar, m.keeper)
	return nil
}
