---
title: libwasmvm staging exit 3 authorizes a public-library fallback
type: gotcha
scope: ["scripts/stage-private-libwasmvm.sh", "Dockerfile", ".goreleaser/build.yaml"]
confidence: 0.99
sources: [832]
updated: 2026-12-18
---
`stage-private-libwasmvm.sh` exit 3 is a build-policy decision: Dockerfile:63–73 and the GoReleaser pre-hooks accept it and fetch public CosmWasm libwasmvm.
Successful staging extracts `internal/api/<lib>.xz` from the resolved module and writes `.libwasmvm-from-module` to suppress that download.
The checked-out script still returns 3 for an unresolved module, an empty module directory, or a missing archive (lines 13–19), without checking whether private forks are required.
Thus a missing private archive can select the public native library rather than fail; PR #832 proposes closing this path but its guard is not present here.
Review staging changes together with both callers: builds requiring private forks must stage their module's native library or return a fatal status other than 3; reserve 3 for legitimate public fallback.
