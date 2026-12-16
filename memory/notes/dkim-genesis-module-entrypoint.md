---
title: DKIM genesis imports must preserve effective revocations through the module entrypoint
type: gotcha
scope: "x/dkim/**"
confidence: 1.0
sources: [752, 771]
updated: 2026-12-16
---
The chain initializes DKIM through `AppModule.InitGenesis`, not `Keeper.InitGenesis`; test revocation round trips through the module's JSON entrypoints.
The checked-out `module.go:111-124` imports params and active records only, losing exported revocations; the activity's fixes are not yet present in this checkout.
Preserving entries alone is insufficient: `GenesisState.Validate` accepts both base64 SHA-256 digests and legacy base64 RSA DER (PKIX or PKCS#1).
`AddDkimPubKeys` delegates to `ValidateDkimPubKeysWithRevocation`, which looks up only `base64(SHA-256(PKCS#1(key)))`; `RevokeDkimPubKey` stores that same identifier.
The checked-out `Keeper.InitGenesis` stores legacy DER strings verbatim, so those accepted entries do not match message-path revocation lookups (PR #771).
Genesis import must normalize legacy RSA entries to the canonical hash while retaining existing digest entries; assert that later registration rejects both RSA encodings.
Also assert unchanged active records and Poseidon hashes: module `SaveDkimPubKeys` stores them as supplied, without recomputation.
Keeper-only tests miss the chain entrypoint; delegating to the keeper also changes validation and zero-size-param defaulting, so review those semantics explicitly.
