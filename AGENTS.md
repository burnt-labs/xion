# AGENTS.md

## Temporary directories

- When creating a temporary application home for `app.NewWasmApp` in `cmd/xiond/root.go`, defer `os.RemoveAll` in the caller that uses the directory (such as `NewRootCmd`), after successful creation; do not defer removal inside a helper that returns the path. Keep the directory alive until application initialization and command construction finish.

## Public and private repositories

`burnt-labs/xion` is the public repository. `burnt-labs/xion_private` holds work that cannot be public yet (embargoed security fixes and anything else that references private repositories).

- **xion_private always stays in sync with xion.** `main` and every `release/vXX` branch point at the same commits in both repositories. The only difference between the two is working branches.
- **Public to private only.** Changes land in xion first and are carried into xion_private. Nothing from xion_private flows back until it is public.
- **Private release lines are `security/vXX`, not `release/vXX`.** The name follows the upstream security repositories. A private branch is created in, and stays in, xion_private, from the matching `release/vXX` there. Only `security/vXX` branches ever reference private repositories (modules, pins, credentials). `main` and `release/vXX` never do, in either repository.
- **`security/v31` in xion_private (formerly `v31`, then `private/v31`) predates this rule.** It is the one line that was not built this way. New private lines are created as `security/vXX` from the start.
- **A private line is built on its own branch and never merges to `main`.** `security/vXX` is created from `release/vXX` in xion_private and stays there. When the embargo lifts (for v34, after Dec 1), the private forks move to the public repositories and are referenced normally from `release/vXX`; the work then lands in xion through the usual PRs, not by merging `security/vXX`.
- **Forks follow upstream.** Private forks of upstream repositories (wasmd, wasmvm and similar) mirror the public fork and upstream branch for branch and tag for tag. Embargoed upstream security branches and `-rc` tags are mirrored exactly as they are from the `sec-cosmos` repositories (`security/<line>`). Our own changes on top of them live under the `xion/` prefix, the same way our public fork lines do: `xion/security/<line>` (for example `xion/security/v0.70.x` in wasmd_private). Only `security/*` and `xion/security/*` branches reference private repositories.
- **Private releases carry `-sec` in the tag.** A tag cut from a `security/vXX` or `xion/security/<line>` branch has a `sec` marker, named after upstream's security repositories. Testnet release candidates are `-sec-rcN`, for example `v34.0.0-sec-rc1`; the final private build is `-sec`, for example `v34.0.0-sec`. A tag without the marker is a public release.
- **All commits are always signed,** in xion, xion_private and every fork. No exceptions for private branches, sync commits or merge commits.
