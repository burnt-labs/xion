---
title: E2E block waits take a delta rather than a target height
type: gotcha
scope: ["e2e_tests/**"]
confidence: 0.97
sources: [911]
updated: 2026-12-31
---
`testutil.WaitForBlocks(ctx, n, chain)` takes a count of additional blocks, not an absolute chain height.
`testlib/proposal_utils.go:93-94` explicitly documents this contract and passes `4`; transaction helpers in `testlib/utils.go` pass `2` and propagate errors.
The checked-out `testlib/zkemail_assertions.go:100-102` still passes `currentHeight + 8`, the over-wait pattern identified in #911; use just the intended delta and check the error.
For upgrade halt checks, distinguish observing a stable halt height from waiting for further block production: `ibc/ibc_upgrade_test.go:234-244` currently waits one block beyond the halt and intentionally exhausts a 45-second context before checking height.
Review wait changes against these semantics rather than treating a smaller argument as a lower target height.
Related upgrade setup contract: [[upgrade-tests-pin-predecessor-image]].
