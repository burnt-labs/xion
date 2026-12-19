---
title: Upgrade suites pin a predecessor image to ensure the upgrade actually runs
type: gotcha
scope: ["e2e_tests/**", ".github/workflows/e2e-tests.yaml"]
confidence: 0.98
sources: [872, 873, 875]
updated: 2026-12-19
---
Upgrade CI must start from the release preceding the target upgrade, rather than depend on GitHub Latest.
`testlib/upgrade_image.go:35-69` implements the working mechanism: `XION_FROM_IMAGE` overrides Latest; `RequireUpgradeFromImage` fails for a pinned image whose major already contains the upgrade, but skips for an unpinned Latest in that situation.
Both app upgrade suites use this helper; `.github/workflows/e2e-tests.yaml:111-115` pins `34.0.0` for the v35 upgrade.
Historical-line PRs #872, #873 and #875 likewise select their own predecessor releases so newer Latest releases cannot bypass the upgrade.
When reviewing an upgrade-line change, check the source-image pin against the target upgrade name and retain the fail-rather-than-skip behavior for explicit pins.
