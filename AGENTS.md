# xion — AGENTS.md

The main Xion blockchain node repository (Cosmos SDK chain). Contains all chain logic, modules, and release infrastructure.

## Key Commands

```bash
make build                  # Build xiond binary
make test                   # Run unit tests
make lint                   # Run golangci-lint
make proto-gen              # Regenerate protobuf types
```

## GitHub Workflows

### Release Flow (most important)

Releasing is triggered by **manually running** `create-release.yaml` via `workflow_dispatch`, or by **pushing a tag** matching `v[0-9]+\.[0-9]+\.[0-9]+` (stable) or `v[0-9]+\.[0-9]+\.[0-9]+-rc[0-9]+` (release candidate).

A manual run must target an existing release tag, never a branch: `check-ref` rejects any ref that is not a `vX.Y.Z` or `vX.Y.Z-rcN` tag before anything is built or published. For example (do not run this as a test, it builds and pushes a release): `gh workflow run create-release.yaml -R burnt-labs/xion --ref v31.0.2-rc2`.

`create-release.yaml` ends with a **draft** GitHub release. Publishing that draft fires `publish-release.yaml`, and the downstream dispatches below wait for it. The Homebrew update does not: the GoReleaser run inside `create-release.yaml` (`exec-goreleaser.yaml`) already opens the `burnt-labs/homebrew-xion` cask PR for a stable tag (`skip_upload: auto` skips it for an rc).

1. **`create-release.yaml`** — Triggered on tag push. Kicks off the full build pipeline.
2. **`publish-release.yaml`** — Triggered on `release:published`. Runs GoReleaser for the Fury packages only (never Homebrew) and triggers downstream repos:
   - → **`burnt-labs/xion-types`** `release.yaml` — regenerates protobuf types for all languages
   - → **`burnt-labs/xion-assets`** — updates chain registry versions (via `repository_dispatch`)
   - → **`burnt-labs/xion-testnet-2`** `create-release.yml` — creates upgrade PR (**rc releases only**)
   - → **`burnt-labs/xion-mainnet-1`** `create-release.yml` — creates upgrade PR (**stable releases only**)

**Homebrew** (`burnt-labs/homebrew-xion`) is updated automatically by GoReleaser in `create-release.yaml` via `HOMEBREW_TAP_TOKEN` — it pushes a branch and creates a PR in homebrew-xion with the release tarballs' checksums. `publish-release.yaml` skips Homebrew: it re-packs the binaries, so its archives hash differently from the release assets.

To republish only the apt/yum/apk packages for a release that is already out (for example after a failed Gemfury upload), dispatch `publish-release.yaml` with `packages_only`; it builds from the release tag itself and skips every downstream dispatch: `gh workflow run publish-release.yaml -R burnt-labs/xion --ref main -f release_tag=v31.0.1 -f packages_only=true`. It is also the only way to get a historical release's packages into the repositories; run those one at a time, because a new dispatch on the same ref cancels the one in progress.

### Reusable Workflows (called by other jobs)

| Workflow | Purpose |
|----------|---------|
| `binaries-darwin.yaml` | Build Darwin binaries |
| `binaries-linux.yaml` | Build Linux binaries |
| `tests.yaml` | Run unit tests |
| `golangci-lint.yaml` | Lint |
| `e2e-tests.yaml` | End-to-end tests |
| `docker-build.yaml` / `docker-push.yaml` | Docker image build/push |
| `exec-goreleaser.yaml` | GoReleaser execution |
| `trigger-types.yaml` | Calls xion-types release workflow |
| `update-swagger.yaml` | Update OpenAPI/Swagger specifications |
| `docker-scout.yaml` | Docker image vulnerability scanning |
| `govulncheck.yaml` | Go dependency scanning, gated on reachable advisories |
| `verify-installers.yaml` | Verify release installers and artifacts |

### CI Workflows

- **`build-test.yaml`** — Triggered on PRs to `main`/`release/*` and `workflow_dispatch`
- **`claude-code-review.yml`** — Claude AI PR review
- **`claude.yml`** — Claude Code agent

## Upstream Triggers

This repo is the **source** of releases — no upstream triggers from other repos.

## Downstream Triggers

On every stable release:
- xion-types regenerates all language types
- xion-assets updates chain registry
- xion-mainnet-1 gets an upgrade PR
- homebrew-xion gets a formula update PR

On every rc release:
- xion-types regenerates all language types
- xion-assets updates chain registry
- xion-testnet-2 gets an upgrade PR

## Secrets Required

| Secret | Purpose |
|--------|---------|
| `GORELEASER_KEY` | GoReleaser Pro license |
| `GPG_PRIVATE_KEY` / `GPG_PASSPHRASE` | Package signing |
| `PEM_PRIVATE_KEY` | Package signing |
| `HOMEBREW_TAP_TOKEN` | Push to homebrew-xion |
| `FURY_TOKEN` | Publish to Gemfury |
| `AWS_OIDC_ROLE` | Docker ECR |
| `DOCKER_HUB_USERNAME` / `DOCKER_HUB_ACCESS_TOKEN` | Docker Hub |
| `BURNT_CLAUDE_API_KEY` | (optional) Used by `claude-code-review.yml` and `claude.yml` Claude Code workflows |

## Temporary directories

- When creating a temporary application home for `app.NewWasmApp` in `cmd/xiond/root.go`, defer `os.RemoveAll` in the caller that uses the directory (such as `NewRootCmd`), after successful creation; do not defer removal inside a helper that returns the path. Keep the directory alive until application initialization and command construction finish.

## Commits, merges and branch history

These rules apply in xion, xion_private and every fork, to people, bots and automation alike. The `protected-history` ruleset enforces the server-side parts on `main` and `release/**`. It has no bypass, admins included.

- **Sign every commit, including local ones.** Keep `commit.gpgsign` and `tag.gpgsign` on, and never turn them off for a commit you "will fix later". If signing fails, stop and fix the signing setup. Don't commit without it.
- **Never push an unsigned commit to any branch,** work branches included. GitHub rejects unsigned commits on `main` and `release/**`, but an unsigned commit on a work branch still reaches them through a merge.
- **Never add attribution.** No `Co-authored-by`, `Signed-off-by`, `Claude-Session` or any other attribution trailer, and no tool or model credit in the message. Credit people in the PR description if needed. Coding tools that add trailers by default must have that setting turned off.
- Never use "Update branch" (`gh pr update-branch`) or any other GitHub write that creates a commit we didn't sign.
- **Never force-push or delete `main` or `release/**`.** History on those branches is final, so fix mistakes forward with a new PR. Rewriting it requires removing the ruleset, and that is twiceburnt's decision.

### Release spine

The canonical release tags from v4 onward must appear in order on the first-parent history of each public release line through its own version.

1. **Create each new `release/vN` from the current tip of `main`.** Fetch the remote branches and tags first. Confirm the preceding release has landed on `main` before cutting the next branch.
2. **Target work PRs only at the intended `release/vN`.** Squash-merge each approved work PR into that release branch after checks pass, so each PR is one commit with one parent. This covers every kind of change, including docs, CI and the upgrade handler rename. Never target `main` with a work PR.
3. **Never push to `release/**`.** Every commit arrives by merging a PR. The only push allowed is the one that creates a new `release/vN`. Never fast-forward a release branch to a reviewed commit, even when a PR shows that commit.
4. **Keep open release branches in order.** When a predecessor advances, refresh the existing branches from oldest to newest. For example, while v35 is on `main`, check `main` → `release/v36` → `release/v37`. Each predecessor’s current tip must be an ancestor of the next branch.
5. **Carry a predecessor forward with a sync PR.** On a work branch cut from the later release, make a signed merge of the predecessor's tip and review the combined tree, preserving changes specific to the later release. Open a PR into the later release branch and merge it with a merge commit, because squashing loses the parent link. This is the only merge commit allowed on a release branch.
6. **Changing the first-parent path of an open release branch is a rebuild.** For example, once v36 lands on `main`, v37 needs the new `main` tip as its base. A rebuild rewrites history, so it is twiceburnt's decision (see above). Rebuild as one signed commit per PR and check that the final tree is unchanged.
7. **Merge releases into `main` in version order.** Only a release branch may merge into `main`. Never squash or rebase a release into `main`. Use a signed merge commit with the reviewed release tip as first parent and the previous `main` tip as second parent. After checks and approvals, fast-forward `main` to that exact commit.
8. **Verify before and after each update.** Fetch current refs and tags. Check that the previous destination tip and the expected predecessor are both ancestors (`git merge-base --is-ancestor`). Check every canonical tag target (`git rev-parse <tag>^{commit}`) in order on the first-parent path (`git rev-list --first-parent <tip>`). If a ref moved during review, recheck the proposed merge against the new tips. Stop on missing or out-of-order commits. Preserve existing tags, including RCs and variants outside the canonical spine.
9. **Check the actual release commit.** Before tagging or building, verify the candidate’s first-parent path. Before signing or publishing, repeat the check on the live tag target and confirm the build ran on that exact commit.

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

## Learned rules

<!-- tribunal:learned-rules:start -->

- When changing module state or genesis handling, add an export/import round-trip test through `AppModule.ExportGenesis` and `AppModule.InitGenesis` (or the application's `ExportAppStateAndValidators` and fresh `InitChain`), not only keeper helpers; assert that security state such as revoked keys and claims survives, and that custom account types unpack correctly.
- When preparing a new upgrade release line, update `XION_FROM_IMAGE` in `.github/workflows/e2e-tests.yaml` to the published image the networks run immediately before that upgrade; do not substitute the latest GitHub release or an image that already contains the upgrade.

- Tribunal's data for this repository (review guidance, memory notes and feedback records) is kept at https://github.com/burnt-labs/xion/tree/tribunal/data; what is kept and who can read it: https://github.com/burnt-labs/tribunal/blob/main/docs/data-policy.md. It is private: ask a Tribunal maintainer for read access.

<!-- tribunal:learned-rules:end -->
