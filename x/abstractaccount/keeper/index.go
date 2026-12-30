package keeper

import (
	"bytes"
	"fmt"
	"slices"

	"cosmossdk.io/collections"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"

	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// RefKey is the index key of one authenticator (authenticator.RefKey).
type RefKey = [authenticator.RefKeySize]byte

// maxIndexedAddressLen is the longest address the index encodes: its length
// is stored in one byte.
const maxIndexedAddressLen = 255

// authenticatorIndexPrefix is the reverse index prefix of one authenticator.
func authenticatorIndexPrefix(ref RefKey) []byte {
	key := make([]byte, 0, len(types.KeyAuthenticatorIndexPrefix)+len(ref))
	key = append(key, types.KeyAuthenticatorIndexPrefix...)
	return append(key, ref[:]...)
}

// authenticatorIndexKey is RefKey(32) ‖ len(address)(1) ‖ address ‖ id(1)
// under the reverse index prefix.
func authenticatorIndexKey(ref RefKey, account sdk.AccAddress, id uint8) []byte {
	key := authenticatorIndexPrefix(ref)
	key = append(key, byte(len(account)))
	key = append(key, account...)
	return append(key, id)
}

// accountAuthenticatorPrefix is the forward index prefix of one account.
func accountAuthenticatorPrefix(account sdk.AccAddress) []byte {
	key := make([]byte, 0, len(types.KeyAccountAuthenticatorPrefix)+1+len(account)+1)
	key = append(key, types.KeyAccountAuthenticatorPrefix...)
	key = append(key, byte(len(account)))
	return append(key, account...)
}

func accountAuthenticatorKey(account sdk.AccAddress, id uint8) []byte {
	return append(accountAuthenticatorPrefix(account), id)
}

// parseAccountRef decodes len(address)(1) ‖ address ‖ id(1).
func parseAccountRef(suffix []byte) (sdk.AccAddress, uint8, error) {
	if len(suffix) < 2 || int(suffix[0]) != len(suffix)-2 || suffix[0] == 0 {
		return nil, 0, types.ErrAuthenticatorState.Wrapf("invalid authenticator index key suffix %X", suffix)
	}
	return sdk.AccAddress(bytes.Clone(suffix[1 : len(suffix)-1])), suffix[len(suffix)-1], nil
}

func validateIndexedAddress(account sdk.AccAddress) error {
	if len(account) == 0 || len(account) > maxIndexedAddressLen {
		return sdkerrors.ErrInvalidAddress.Wrapf("account address of %d bytes cannot be indexed", len(account))
	}
	return nil
}

// forwardEntries is what the index holds for one account: the RefKey under
// each authenticator id, and the keys of entries that do not decode.
type forwardEntries struct {
	refs      map[uint8]RefKey
	malformed [][]byte
}

// readForwardEntries collects the forward entries in [start, end) for the
// given accounts, keyed by address. Entries of other addresses are ignored.
func (k Keeper) readForwardEntries(ctx sdk.Context, start, end []byte, accounts map[string]*forwardEntries) error {
	iter := ctx.KVStore(k.storeKey).Iterator(start, end)
	for ; iter.Valid(); iter.Next() {
		key := iter.Key()
		if len(key) < 3 {
			continue
		}
		addrLen := int(key[1])
		entries, ok := accounts[string(key[2:min(len(key), 2+addrLen)])]
		if !ok {
			continue
		}
		if len(key) != 2+addrLen+1 || len(iter.Value()) != authenticator.RefKeySize {
			entries.malformed = append(entries.malformed, bytes.Clone(key))
			continue
		}
		entries.refs[key[len(key)-1]] = RefKey(iter.Value())
	}
	return iter.Close()
}

// ReconcileAccountIndex makes the account's forward and reverse entries equal its contract's current
// authenticators. Deleting an absent entry is a no-op. Unparseable entries are skipped and logged.
func (k Keeper) ReconcileAccountIndex(ctx sdk.Context, account sdk.AccAddress) error {
	if err := validateIndexedAddress(account); err != nil {
		return err
	}
	have := &forwardEntries{refs: map[uint8]RefKey{}}
	prefix := accountAuthenticatorPrefix(account)
	if err := k.readForwardEntries(ctx, prefix, storetypes.PrefixEndBytes(prefix), map[string]*forwardEntries{string(account): have}); err != nil {
		return err
	}
	stored, err := k.ContractAuthenticators(ctx, account)
	if err != nil {
		return err
	}
	k.reconcile(ctx, account, have, stored)
	return nil
}

// reconcile brings the account's entries from have to stored, its contract's
// current authenticators.
func (k Keeper) reconcile(ctx sdk.Context, account sdk.AccAddress, have *forwardEntries, stored map[uint8][]byte) {
	want := make(map[uint8]RefKey, len(stored))
	for id, raw := range stored {
		a, err := authenticator.Parse(raw)
		if err != nil {
			k.Logger(ctx).Info("authenticator not indexed: unparseable entry",
				"account", account.String(), "authenticator_id", id, "error", err.Error())
			continue
		}
		want[id] = authenticator.RefKey(a)
	}

	store := ctx.KVStore(k.storeKey)
	for _, key := range have.malformed {
		store.Delete(key)
	}

	ids := make([]uint8, 0, len(want)+len(have.refs))
	for id := range want {
		ids = append(ids, id)
	}
	for id := range have.refs {
		if _, ok := want[id]; !ok {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)

	for _, id := range ids {
		old, hadOld := have.refs[id]
		ref, hasNew := want[id]
		if hadOld && hasNew && old == ref {
			continue
		}
		if hadOld {
			store.Delete(authenticatorIndexKey(old, account, id))
			if !hasNew {
				store.Delete(accountAuthenticatorKey(account, id))
			}
		}
		if hasNew {
			store.Set(accountAuthenticatorKey(account, id), bytes.Clone(ref[:]))
			store.Set(authenticatorIndexKey(ref, account, id), []byte{})
		}
	}
}

// HasAuthenticatorIndexEntry reports whether the index records that account
// holds the authenticator ref under id.
func (k Keeper) HasAuthenticatorIndexEntry(ctx sdk.Context, ref [32]byte, account sdk.AccAddress, id uint8) bool {
	if validateIndexedAddress(account) != nil {
		return false
	}
	return ctx.KVStore(k.storeKey).Has(authenticatorIndexKey(ref, account, id))
}

// IterateAccountsByAuthenticator calls cb for every account holding the
// authenticator ref, in key order, until cb returns true.
func (k Keeper) IterateAccountsByAuthenticator(ctx sdk.Context, ref [32]byte, cb func(account sdk.AccAddress, id uint8) bool) {
	prefix := authenticatorIndexPrefix(ref)
	iter := storetypes.KVStorePrefixIterator(ctx.KVStore(k.storeKey), prefix)
	defer iter.Close()
	for ; iter.Valid(); iter.Next() {
		account, id, err := parseAccountRef(iter.Key()[len(prefix):])
		if err != nil {
			k.Logger(ctx).Error("skipping malformed authenticator index entry", "error", err.Error())
			continue
		}
		if cb(account, id) {
			return
		}
	}
}

// ------------------------------ Index backfill ------------------------------

func (k Keeper) getAuthenticatorIndexState(ctx sdk.Context) (types.AuthenticatorIndexState, error) {
	var state types.AuthenticatorIndexState
	bz := ctx.KVStore(k.storeKey).Get(types.KeyAuthenticatorIndexState)
	if bz == nil {
		return state, nil
	}
	if err := k.cdc.Unmarshal(bz, &state); err != nil {
		return types.AuthenticatorIndexState{}, types.ErrAuthenticatorState.Wrapf("authenticator index state: %s", err)
	}
	return state, nil
}

// GetAuthenticatorIndexState returns the progress of the index sweep. A
// chain that never started one returns STATUS_UNSPECIFIED.
func (k Keeper) GetAuthenticatorIndexState(ctx sdk.Context) types.AuthenticatorIndexState {
	state, err := k.getAuthenticatorIndexState(ctx)
	if err != nil {
		k.Logger(ctx).Error("reading the authenticator index state", "error", err.Error())
	}
	return state
}

func (k Keeper) setAuthenticatorIndexState(ctx sdk.Context, state types.AuthenticatorIndexState) {
	ctx.KVStore(k.storeKey).Set(types.KeyAuthenticatorIndexState, k.cdc.MustMarshal(&state))
}

// StartAuthenticatorIndexBackfill starts a sweep over every x/auth account
// from the beginning. Each block's end block then visits the next batch.
func (k Keeper) StartAuthenticatorIndexBackfill(ctx sdk.Context) {
	k.setAuthenticatorIndexState(ctx, types.AuthenticatorIndexState{
		Status:        types.AuthenticatorIndexState_STATUS_RUNNING,
		StartedHeight: ctx.BlockHeight(),
	})
}

// RunAuthenticatorIndexBackfill visits up to maxVisits x/auth accounts after the cursor and
// reconciles each AbstractAccount; marks COMPLETE when the iterator ends. It stops early once
// reading authenticators has used types.IndexBackfillBlockReadGas, and the next call resumes there.
func (k Keeper) RunAuthenticatorIndexBackfill(ctx sdk.Context, maxVisits int) error {
	state, err := k.getAuthenticatorIndexState(ctx)
	if err != nil {
		return err
	}
	if state.Status != types.AuthenticatorIndexState_STATUS_RUNNING || maxVisits <= 0 {
		return nil
	}
	if k.accounts == nil {
		return types.ErrIndexUnavailable.Wrap("the account keeper does not expose its account collection")
	}

	var ranger collections.Ranger[sdk.AccAddress]
	if len(state.Cursor) > 0 {
		ranger = new(collections.Range[sdk.AccAddress]).StartExclusive(sdk.AccAddress(state.Cursor))
	}
	start := state.Visited
	batch, done, err := k.collectBatch(ctx, ranger, maxVisits, &state)
	if err != nil {
		return err
	}

	// The batch's existing forward entries are read with one iterator per
	// address length: accounts are visited in address order, so each range
	// holds little beyond the batch's own accounts.
	entries := make(map[string]*forwardEntries, len(batch))
	bounds := map[int][2]sdk.AccAddress{}
	for _, visit := range batch {
		address := visit.address
		if validateIndexedAddress(address) != nil {
			continue
		}
		entries[string(address)] = &forwardEntries{refs: map[uint8]RefKey{}}
		b, seen := bounds[len(address)]
		if !seen || bytes.Compare(address, b[0]) < 0 {
			b[0] = address
		}
		if !seen || bytes.Compare(address, b[1]) > 0 {
			b[1] = address
		}
		bounds[len(address)] = b
	}
	lengths := make([]int, 0, len(bounds))
	for l := range bounds {
		lengths = append(lengths, l)
	}
	slices.Sort(lengths)
	for _, l := range lengths {
		b := bounds[l]
		end := accountAuthenticatorPrefix(b[1])
		if err := k.readForwardEntries(ctx, accountAuthenticatorPrefix(b[0]), storetypes.PrefixEndBytes(end), entries); err != nil {
			return err
		}
	}

	var readGas storetypes.Gas
	for i, visit := range batch {
		if readGas >= types.IndexBackfillBlockReadGas {
			// Resume after the last account handled.
			last := batch[i-1]
			state.Cursor, state.Visited, done = last.address, start+last.visits, false
			break
		}
		address := visit.address
		have, ok := entries[string(address)]
		if !ok {
			k.Logger(ctx).Info("authenticator index sweep: account skipped",
				"account", address.String(), "error", "address cannot be indexed")
			continue
		}
		indexed, gas := k.reconcileIsolated(ctx, address, have)
		if indexed {
			state.IndexedAccounts++
		}
		readGas += gas
	}
	if done {
		state.Status = types.AuthenticatorIndexState_STATUS_COMPLETE
		state.CompletedHeight = ctx.BlockHeight()
	}
	k.setAuthenticatorIndexState(ctx, state)
	return nil
}

// sweepVisit is an abstract account of a batch, and how many accounts the
// batch had visited when it reached it, itself included.
type sweepVisit struct {
	address sdk.AccAddress
	visits  uint64
}

// collectBatch visits up to maxVisits x/auth accounts in ranger, advancing
// state's cursor and visit count, and returns the abstract accounts among
// them and whether the accounts are exhausted.
func (k Keeper) collectBatch(
	ctx sdk.Context, ranger collections.Ranger[sdk.AccAddress], maxVisits int, state *types.AuthenticatorIndexState,
) ([]sweepVisit, bool, error) {
	iter, err := k.accounts.Iterate(ctx, ranger)
	if err != nil {
		return nil, false, err
	}
	defer iter.Close()

	var batch []sweepVisit
	for visits := 0; iter.Valid() && visits < maxVisits; iter.Next() {
		visits++
		address, err := iter.Key()
		if err != nil {
			return nil, false, err
		}
		state.Cursor = bytes.Clone(address)
		state.Visited++

		account, err := iter.Value()
		if err != nil {
			k.Logger(ctx).Error("authenticator index sweep: undecodable account",
				"address", address.String(), "error", err.Error())
			continue
		}
		if _, ok := account.(*types.AbstractAccount); ok {
			batch = append(batch, sweepVisit{address: sdk.AccAddress(state.Cursor), visits: uint64(visits)})
		}
	}
	return batch, !iter.Valid(), nil
}

// reconcileIsolated reconciles one account so that its state never stops the
// sweep, and returns the gas its contract read used. That read is limited to
// types.IndexBackfillAccountReadGas and ends before the first write, so an
// account whose state is too large or fails to read is skipped with nothing
// written.
func (k Keeper) reconcileIsolated(ctx sdk.Context, account sdk.AccAddress, have *forwardEntries) (ok bool, readGas storetypes.Gas) {
	meter := storetypes.NewGasMeter(types.IndexBackfillAccountReadGas)
	defer func() {
		readGas = meter.GasConsumed()
		if r := recover(); r != nil {
			k.Logger(ctx).Error("authenticator index sweep: account skipped",
				"account", account.String(), "panic", fmt.Sprint(r))
			ok = false
		}
	}()
	stored, err := func() (map[uint8][]byte, error) {
		// ctx's meter is charged for the read even when it ends at the limit.
		defer func() { ctx.GasMeter().ConsumeGas(meter.GasConsumed(), "authenticator index sweep read") }()
		return k.ContractAuthenticators(ctx.WithGasMeter(meter), account)
	}()
	if err != nil {
		k.Logger(ctx).Info("authenticator index sweep: account skipped",
			"account", account.String(), "error", err.Error())
		return false, 0
	}
	k.reconcile(ctx, account, have, stored)
	return true, 0
}
