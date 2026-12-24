package types

const (
	ModuleName        = "abstractaccount"
	StoreKey          = ModuleName
	TransientStoreKey = ModuleName + "_transient"
)

var (
	// Module parameters
	KeyParams = []byte{0x00}

	// We give each AbstractAccount an ID - The first to be registered gets an ID
	// of 1, the second gets 2, so on.
	//
	// This is used to determine the account smart contract's label. Specifically,
	// the label is `abstractaccount/{id}`.
	//
	// The label is only for identifying contracts; it doesn't impact the actual
	// working of these contract any way. However, I just like everything cleanly
	// and uniquely labeled.
	KeyNextAccountID = []byte{0x01}

	// In the AnteHandler, if the tx only has one sender and this sender is an
	// AbstractAccount, we store its address here. This way, in the PostHandler,
	// we know whether to call the after_tx method.
	KeySignerAddress = []byte{0x02}

	// KeyAccountAddressPrefix stores the authoritative mapping from a
	// length-prefixed sender followed by the salt to an AbstractAccount address.
	KeyAccountAddressPrefix = []byte{0x03}

	// KeyClassicalPolicy stores the chain's classical signature policy.
	KeyClassicalPolicy = []byte{0x04}

	// KeyGuardianSet stores the set of accounts that can tighten the
	// classical signature policy.
	KeyGuardianSet = []byte{0x05}

	// KeyGuardianApprovalPrefix prefixes each guardian's pending approval,
	// keyed by the guardian's address bytes.
	KeyGuardianApprovalPrefix = []byte{0x06}

	// KeyAuthenticatorIndexPrefix prefixes the authenticator to account
	// index: RefKey(32) ‖ len(address)(1) ‖ address ‖ authenticator id(1),
	// with an empty value.
	KeyAuthenticatorIndexPrefix = []byte{0x07}

	// KeyAccountAuthenticatorPrefix prefixes the account to authenticator
	// index: len(address)(1) ‖ address ‖ authenticator id(1), with the RefKey
	// as the value.
	KeyAccountAuthenticatorPrefix = []byte{0x08}

	// KeyAuthenticatorIndexState stores the progress of the sweep that
	// indexes the authenticators of existing accounts.
	KeyAuthenticatorIndexState = []byte{0x09}

	// KeyAccountKeysPrefix prefixes the post-quantum keys registered for each
	// regular account, keyed by the account's address bytes.
	KeyAccountKeysPrefix = []byte{0x0A}
)

// IndexBackfillVisitsPerBlock is the number of x/auth accounts the index
// sweep visits at the end of each block.
const IndexBackfillVisitsPerBlock = 1000

// IndexBackfillAccountReadGas is the most store gas the sweep spends reading
// one account's authenticators. An account that needs more is skipped: about
// 1.6 MB of entries, over twice what 256 ML-DSA-65 authenticators take. A
// later transaction that changes its authenticators still indexes it.
const IndexBackfillAccountReadGas = 5_000_000

// IndexBackfillBlockReadGas is the store gas for reading authenticators after
// which the sweep leaves the rest of its accounts to the next block. The last
// account read can take the total past it by IndexBackfillAccountReadGas.
const IndexBackfillBlockReadGas = 20_000_000

// GuardianApprovalKey is the store key of a guardian's pending approval.
func GuardianApprovalKey(guardian []byte) []byte {
	key := make([]byte, 0, len(KeyGuardianApprovalPrefix)+len(guardian))
	key = append(key, KeyGuardianApprovalPrefix...)
	return append(key, guardian...)
}

// AccountKeysKey is the store key of an account's registered keys.
func AccountKeysKey(addr []byte) []byte {
	key := make([]byte, 0, len(KeyAccountKeysPrefix)+len(addr))
	key = append(key, KeyAccountKeysPrefix...)
	return append(key, addr...)
}
