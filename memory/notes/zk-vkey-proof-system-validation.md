---
title: ZK genesis key validation must dispatch on each key's proof system
type: gotcha
scope: "x/zk/**"
confidence: 1.0
sources: [791, 801]
updated: 2026-12-17
---
Use `types.ValidateVKeyForProofSystem(bytes, max, vkey.ProofSystem)` for generic verification-key admission, including genesis import.
`ValidateVKeyBytes` is specifically the Circom JSON parser; the dispatcher selects gnark binary or UltraHonk validation and treats UNSPECIFIED as Circom Groth16.
`AddVKey`, `UpdateVKey`, and `GenesisState.Validate` already use that dispatcher; the checked-out `Keeper.InitGenesis:119-122` still calls the Circom-only helper, the mismatch addressed by PRs #791/#801.
`AppModule.InitGenesis` delegates to that keeper, while export preserves the stored proof system and bytes.
Review round trips through module JSON export into a fresh module with one key of each system, preserving IDs, names, systems and bytes; also reject bytes mislabeled as another system.
Default-genesis-only tests exercise Circom and miss this cross-path contract. Related entrypoint testing lesson: [[dkim-genesis-module-entrypoint]].
