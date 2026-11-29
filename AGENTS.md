# AGENTS.md

## Temporary directories

- When creating a temporary application home for `app.NewWasmApp` in `cmd/xiond/root.go`, defer `os.RemoveAll` in the caller that uses the directory (such as `NewRootCmd`), after successful creation; do not defer removal inside a helper that returns the path. Keep the directory alive until application initialization and command construction finish.

## Public and private repositories

`burnt-labs/xion` is the public repository. `burnt-labs/xion_private` holds work that cannot be public yet (embargoed security fixes and anything else that references private repositories).

- **xion_private always stays in sync with xion.** `main` and every `release/vXX` branch point at the same commits in both repositories. The only difference between the two is working branches.
- **Public to private only.** Changes land in xion first and are carried into xion_private. Nothing from xion_private flows back until it is public.
- **Private release lines are `private/vXX`, not `release/vXX`.** A private branch is created in, and stays in, xion_private, from the matching `release/vXX` there. Only `private/vXX` branches ever reference private repositories (modules, pins, credentials). `main` and `release/vXX` never do, in either repository.
- **`v31` in xion_private is an anomaly.** It predates this rule and is kept as is. It is not a pattern: new private release lines are named `private/vXX`.
- **Private releases are tagged `-privN`.** A tag cut from a `private/vXX` branch carries a `-privN` suffix, the way a release candidate carries `-rcN`, for example `v34.0.0-priv1`. A tag without that suffix is a public release.
