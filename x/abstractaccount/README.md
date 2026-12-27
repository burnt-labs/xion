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

## Classical signature policy

The module holds a chain-wide policy for classical signatures, meaning every
signature that rests on elliptic curves, RSA or pairings. It is an emergency
switch: if those schemes can no longer be trusted, the chain can stop accepting
them while accounts that sign with ML-DSA-65 keep working.

The policy has one mode per account class:

| Class | Signers it covers |
|---|---|
| `smart_accounts` | `AbstractAccount` signers |
| `base_accounts` | every other signer: base and vesting accounts, legacy multisig |

Each mode is one of:

| Mode | Effect |
|---|---|
| `CLASSICAL_MODE_ALLOWED` | classical signatures are accepted (today's behaviour) |
| `CLASSICAL_MODE_ENROLL_ONLY` | reserved; cannot be set until a classical signature can enroll a post-quantum key |
| `CLASSICAL_MODE_FROZEN` | every classical signature is rejected |

Both modes ship as `CLASSICAL_MODE_ALLOWED`: the v4 module migration and the
default genesis write that, with an empty guardian set. While both modes are
allowed, the check does one gas-free store read, so transaction gas and
behaviour are unchanged.

### What counts as classical

The check runs at the start of the signature step of the ante handler and looks
at every signer of the transaction, so fee payers, authz grantees and
multi-signer transactions are all covered.

- A base account is post-quantum only when its public key is ML-DSA-65
  (`/cosmos.crypto.mldsa65.PubKey`), or a legacy multisig whose every member is
  ML-DSA-65.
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

- IBC relaying stops until relayers sign with ML-DSA-65: relayer transactions
  are classified like any other.
- Validator operator messages, consensus key rotation included, need ML-DSA-65
  operator keys. Rotate before any freeze.
- Under a base-account freeze, governance runs only on stake whose voters sign
  with ML-DSA-65.
- New smart-account registration stops while registrars sign with secp256k1.
- dApps that sign with secp256k1 session keys stop.
- Smart accounts whose contract stores authenticators under another layout
  fail closed.

## License

(c) larry0x, 2023 - [Apache 2.0](./LICENSE).
