---
title: DKIM genesis imports must preserve effective revocations through the module entrypoint
type: gotcha
scope: "x/dkim/**"
confidence: 1.0
sources: [752, 771, 903]
updated: 2026-12-25
---
The chain initializes DKIM through `AppModule.InitGenesis`, not `Keeper.InitGenesis`; test revocation round trips through the module's JSON entrypoints.
Both entrypoints now restore `RevokedKeys` using `types.CanonicalRevokedPubKey`; the module does so before saving active records (`module.go:119-133`).
The registry's lookup identifier is standard base64 of SHA-256(PKCS#1(key)), shared by `RevokeDkimPubKey` and registration validation.
Genesis accepts legacy RSA DER (PKIX or PKCS#1) as well as 32-byte digests; import must normalize both into that exact identifier.
The checkout normalizes DER but still returns digest text verbatim (`types/genesis.go:127-129`): `DecodePubKeyWithLimit` accepts base64 line breaks, leaving equivalent digest text unmatched by canonical lookups.
PR #903 addresses this by re-encoding decoded digest bytes with `base64.StdEncoding.EncodeToString`; test noncanonical digest text as well as both RSA encodings through export/import and subsequent registration rejection.
Preserve active records and supplied Poseidon hashes: the module uses `SaveDkimPubKeys` without recomputation.
Keeper-only tests miss the chain entrypoint; delegating to the keeper also changes validation and zero-size-param defaulting, so review those semantics explicitly.
