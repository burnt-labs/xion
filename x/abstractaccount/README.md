# x/abstractaccount

Module that implements the `AbstractAccount` type and ante/post handler logic.

## Stable registration addresses

The module owns the stable account-address namespace while preserving
caller-selected, allowlisted account implementations:

- `address_derivation_hash` is the immutable 32-byte namespace used for every
  abstract-account address. It is address input, not executable code.
- `registration_enabled` lets governance pause new registrations without
  changing the namespace or blocking address queries.
- `MsgRegisterAccount.code_id` selects the contract code instantiated at the
  derived address. The existing allowlist still controls that selection.
- Registration calls the Wasm keeper's abstract-account-specific extension to
  instantiate the selected code directly at the address derived from
  `(address_derivation_hash, sender, salt)`.
- `AccountAddress(sender, salt)` returns the registered address or predicts that
  same stable address without depending on a code ID or checksum lookup.

There is no bootstrap contract or registration-time migration. Each selected
implementation only needs to accept its own instantiate message. Later contract
migrations continue to use the normal Wasm migration path.

The `(sender, salt) -> address` registry makes duplicate prevention a chain
invariant. Indexers may still provide history and analytics, but are not part
of registration correctness.

The v3 module migration leaves `address_derivation_hash` empty and
`registration_enabled` false. A chain upgrade must configure the chain-specific
hash and explicitly enable registration.

Genesis and chain upgrade handlers call the keeper's trusted `SetParams` path,
which can initialize the hash but does not enforce runtime immutability. An
upgrade must preserve an already configured hash. Changing it creates a
different address namespace and is unsupported.

AA-API and other clients should query `AccountAddress(sender, salt)` before
constructing address-bound authenticator credentials. Clients must not derive
correctness from the requested code ID or checksum.

Existing registration clients retain the same `MsgRegisterAccount` field
layout. The `code_id` continues to select the implementation, while the module
parameter independently controls the address.

## Account keys

A regular account (one that signs with its own key, not a smart account) can
register post-quantum keys and sign with them at the same address. Nothing on
the account changes: address, public key, account number, sequence and vesting
schedule stay as they are, so wallets, explorers and integrations that read it
keep working.

`MsgSetAccountKeys` stores a threshold and up to seven keys. Each key is
ML-DSA-65 or ML-DSA-87 (FIPS 204):

| Scheme | Number | Public key | Signature |
| --- | --- | --- | --- |
| `KEY_SCHEME_ML_DSA_65` | 1 | 1,952 bytes | 3,309 bytes |
| `KEY_SCHEME_ML_DSA_87` | 2 | 2,592 bytes | 4,627 bytes |

- An account with a single key registers one key. A multisig registers a set
  whose threshold is at least the number of signatures its own key needs. Nested
  multisigs count: a 1-of-1 multisig that holds a 2-of-2 needs two. A multisig
  that needs more than seven signatures cannot register.
- The message must be in a transaction the account itself signs. Authz grants,
  contracts, interchain accounts and governance cannot register keys for it,
  even when the account signs the transaction that leads to them.
- Each key proves that it can sign (see below).
- **Once keys are registered, only a transaction signed with them can replace
  them.** An account that loses them keeps its own key, and can still move its
  funds with it, but cannot register others. Under a classical freeze it cannot
  sign at all.
- Smart accounts, module accounts, accounts without a public key (contracts,
  interchain accounts) and accounts that already hold an ML-DSA-65 key cannot
  register keys. That includes a multisig with an ML-DSA-65 member: if its other
  members are classical, it must move to a new account to be post-quantum.

### Registering keys

`proofs` holds one signature per key, in the order of the keys, over these
bytes (every number is a big-endian `uint32`):

1. the text `abstractaccount.v1.MsgSetAccountKeys`
2. the chain ID's length, then the chain ID
3. the address's length, then the bech32 address
4. the threshold
5. for each key: its scheme number, its length, then the key

`xiond tx abstract-account account-keys-proof-bytes` prints them in base64, and
`xiond tx abstract-account set-account-keys` checks the proofs and sends the
message. Pass `--chain-id` to both, and `--gas auto --gas-adjustment 1.5` to the
second: one ML-DSA-87 key takes over 210,000 gas, and the default is 200,000.
`--gas auto` cannot simulate a multisig, or replacing registered keys. Set `--gas`
to a number for those: two ML-DSA-65 keys and one ML-DSA-87 key registered by a
2-of-3 multisig take about 470,000 gas. To replace registered keys, also pass
`--generate-only` and sign with the registered keys as described below: the command
signs with the account's own key, and that transaction fails and still pays its fee.

**Registering keys does not turn the account's own key off.** Both can sign. The
classical signature policy below turns classical keys off for every account.

**Register early, while only you hold the account's own key.** The first
registration needs only that key. Someone else who has it can register keys of
their own first, and no transaction or governance proposal can undo that for you.
Once you have registered, a stolen account key cannot replace your registered
keys. It can still sign transactions and move funds until classical signatures are
switched off, and authz grants it made before then keep working.

### Signing with registered keys

Build and sign the transaction as for any account, with these differences:

- Sign the usual sign bytes (`SIGN_MODE_DIRECT` or
  `SIGN_MODE_LEGACY_AMINO_JSON`) in pure mode with an empty context. Do not hash
  them first.
- Put the ML-DSA signature where the account's signature goes. With two or more
  registered keys, use a multisig signature whose bit array has one bit per
  registered key, in their order. With one registered key, use a plain signature
  (`ModeInfo.Single`), also when the account itself is a multisig. In
  `SIGN_MODE_DIRECT` the bit array is part of the sign bytes, so agree on who
  signs first.
- Put the account's own public key in `SignerInfo.public_key`, or leave it out.
  An account whose registered keys are all ML-DSA-65 can put those there
  instead: the key itself (`/cosmos.crypto.mldsa65.PubKey`), or for two or more
  a `LegacyAminoPubKey` with the registered threshold and order. That is what a
  wallet built for the Cosmos SDK's account rekeying (ADR-034) sends. A node
  that runs an application mempool needs the account's own key to identify the
  sender. An ML-DSA-87 key cannot be attached.
- To estimate gas, simulate with a placeholder signature of the real size and
  one of the two sign modes above in `mode_info`. Signature bytes are most of
  the cost. An empty signature, or `SIGN_MODE_UNSPECIFIED`, counts as the
  account's own key: it is priced as that key, cannot simulate replacing the
  registered keys, and is refused under a classical freeze.

The chain checks a signature against the registered keys when it has exactly
their size and one of the two sign modes, and against the account's own key
otherwise. Verifying costs x/auth's
`sig_verify_cost_mldsa65` for ML-DSA-65 and 8/5 of it for ML-DSA-87.

## Classical signature policy

The module holds a chain-wide policy for classical signatures, meaning every
signature that rests on elliptic curves, RSA or pairings. It is an emergency
switch: if those schemes can no longer be trusted, the chain can stop accepting
them while accounts that sign with ML-DSA keys keep working.

The policy has one mode per account class:

| Class | Signers it covers |
|---|---|
| `smart_accounts` | `AbstractAccount` signers |
| `base_accounts` | every other signer: base and vesting accounts, legacy multisig |

Each mode is one of:

| Mode | Effect |
|---|---|
| `CLASSICAL_MODE_ALLOWED` | classical signatures are accepted (today's behaviour) |
| `CLASSICAL_MODE_ENROLL_ONLY` | reserved; cannot be set in this release |
| `CLASSICAL_MODE_FROZEN` | every classical signature is rejected |

Both modes ship as `CLASSICAL_MODE_ALLOWED`: the v4 module migration and the
default genesis write that, with an empty guardian set. While both modes are
allowed, the check does one gas-free store read, so transaction gas and
behaviour are unchanged.

### What counts as classical

The check runs at the start of the signature step of the ante handler and looks
at every signer of the transaction, so fee payers, authz grantees and
multi-signer transactions are all covered.

- A base account is post-quantum only when it signs with its registered
  [account keys](#account-keys), its public key is ML-DSA-65
  (`/cosmos.crypto.mldsa65.PubKey`), or it is a legacy multisig whose every
  member is ML-DSA-65.
- A smart account is classified by the authenticator its credential selects
  (the first credential byte), read from the account contract's
  `authenticators` map. `MlDsa65` is post-quantum. `Jwt` is post-quantum only
  when every key that verifies its x/jwk audience's tokens is ML-DSA-65: the
  audience's stored key or, for an audience bound to a trusted issuer, the
  issuer's active and retiring keys. Every other kind is classical.
- Anything the check cannot classify is classical: an unknown key type or
  authenticator kind, a missing authenticator, a contract with another storage
  layout, a missing audience, or an audience bound to an issuer that was removed
  or has no keys.
- In simulation, a signer with no public key or an empty credential is not
  classified.

A rejected transaction fails with `classical signature rejected by the chain's
signature policy` (code 30).

### Who can change it

- **Governance** sets the policy in either direction with
  `MsgSetClassicalPolicy`, and installs the guardian set with
  `MsgUpdateGuardianSet`: up to 16 guardians (bech32 addresses, sorted
  ascending), a threshold, and an approval lifetime of up to 7 days. Both
  messages clear pending guardian approvals.
- **Guardians** can only tighten. Each sends `MsgGuardianApprove` with a target
  policy that is at least as strict in both classes and stricter in one. The
  target applies once `threshold` guardians of the current set have unexpired
  approvals for the same target. A guardian must be a base account holding an
  ML-DSA-65 public key, and that key must sign the transaction that has the
  approval as one of its own messages: an approval executed for the guardian by
  an authz grantee, a contract or interchain accounts is rejected (code 37),
  even in a transaction the guardian signs. No guardian action can loosen the
  policy.
- The guardian set is empty after the upgrade, so until governance installs
  one only governance can change the policy. Loosening after a freeze takes
  governance or a chain upgrade.

Query the current state with `xiond q abstract-account classical-policy` (REST:
`/abstractaccount/v1/classical_policy`). A guardian approves with
`xiond tx abstract-account guardian-approve [smart-accounts-mode] [base-accounts-mode]`,
where each mode is `allowed` or `frozen`. Governance messages are submitted as
proposals.

### Consequences of `FROZEN`

Before freezing a class, operators should expect:

- Base accounts with a classical key that have not registered
  [account keys](#account-keys) cannot sign, and cannot register them until the
  freeze is lifted.
- IBC relaying stops until relayers sign with ML-DSA keys: relayer transactions
  are classified like any other.
- Validator operator messages, consensus key rotation included, need ML-DSA
  operator keys. Rotate before any freeze.
- Under a base-account freeze, governance runs only on stake whose voters sign
  with ML-DSA keys.
- New smart-account registration stops while registrars sign with secp256k1.
- dApps that sign with secp256k1 session keys stop.
- Smart accounts whose contract stores authenticators under another layout
  fail closed.

## License

(c) larry0x, 2023 - [Apache 2.0](./LICENSE).
