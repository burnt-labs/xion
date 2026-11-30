---
title: Release builds must propagate the selected tag into GoReleaser
type: gotcha
scope: "{.github/workflows/*.yaml,make/build.mk,scripts/release_workflow_test.go}"
confidence: 0.99
sources: [693]
updated: 2026-11-30
---
GoReleaser's automatic tag selection is ambiguous when a stable tag and its rc share HEAD; v31.0.1 shipped reporting v31.0.1-rc1 this way.
Linux and Darwin binary workflows set `GORELEASER_CURRENT_TAG` to the triggering tag (empty on branch/PR builds).
Both `build-local` and `build-all` explicitly forward that environment variable into the goreleaser-cross container; setting it only on the host is insufficient.
The package publication job instead checks out `refs/tags/<resolved tag>` and sets `GORELEASER_CURRENT_TAG` to that same resolved tag, including for manual dispatches.
Preserve this end-to-end tag identity when changing build orchestration; `TestReleaseBinariesPinCurrentTag` and `TestPublishFuryPackagesResolvedTag` pin the contract in `scripts/release_workflow_test.go`.
