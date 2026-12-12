---
title: DKIM genesis round trips must exercise the module entrypoint
type: gotcha
scope: "x/dkim/**"
confidence: 1.0
sources: [752]
updated: 2026-12-12
---
The chain initializes DKIM through `AppModule.InitGenesis`, not `Keeper.InitGenesis` (`app/app.go` registers the module and invokes `ModuleManager.InitGenesis`).
In the checked-out code, `x/dkim/module.go:111-124` stores params and active records only: exported `RevokedPubkeys` are lost on import. PR #752 targets this real omission.
`Keeper.InitGenesis` restores revoked entries, but its validation and zero-size-param defaulting differ from the module path (`keeper/keeper.go:87-120`); delegating to it is not behavior-neutral.
The module's `SaveDkimPubKeys` stores active records as supplied, including their Poseidon hashes, without recomputation.
Review genesis fixes with a round trip through `AppModule.ExportGenesis` and `AppModule.InitGenesis`, asserting revocation persistence and unchanged active records; keeper-only tests miss this path.
