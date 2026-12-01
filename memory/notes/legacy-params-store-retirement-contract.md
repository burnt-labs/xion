---
title: Legacy params store retirement requires coordinated migration wiring changes
type: module
scope: "{app/**,x/globalfee/**,x/jwk/**}"
confidence: 0.99
sources: [724]
updated: 2026-12-01
---
The `params` KV store remains a dependency of the globalfee 2→3 and jwk 3→4 migrations even though those migrations already ran on both networks.
`app/app.go` mounts `legacyParamsStoreKey` and passes its KVStoreService plus LegacyAmino to both module constructors; their `RegisterServices` methods still register the legacy migrators.
`app/upgrades.go` explicitly requires a store deletion in an upgrade plus removal of this module wiring to retire the store; removing an unrelated upgrade repair does not retire it.
`TestNextUpgradeHandler` seeds the legacy store and verifies migration into both keepers using older module versions.
Review store cleanup as a coordinated on-chain store upgrade and constructor/migrator change, preserving the legacy migration test while that path remains supported.
