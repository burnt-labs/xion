#!/usr/bin/env bash
# Print the tag a release's changelog starts from: the recommended version of
# the upgrade that is live on the release's own network. A release candidate is
# compared with testnet, a final version with mainnet. The previous git tag is
# the wrong base, because it is often a candidate that was never deployed.
#
# Usage: scripts/changelog-base.sh <release-tag>
set -euo pipefail

tag=${1:?usage: changelog-base.sh <release-tag>}
commit=$(git rev-parse --verify --quiet "refs/tags/${tag}^{commit}") || {
  echo "unknown release tag: $tag" >&2
  exit 1
}

case "$tag" in
  *-*) network=xion-testnet-2 ;;
  *) network=xion-mainnet-1 ;;
esac

fetch() { curl -fsSL --retry 3 --retry-all-errors --max-time 20 "$1"; }

# A base must be a tag in the release's own history, and not the release itself.
usable() {
  local base
  base=$(git rev-parse --verify --quiet "refs/tags/$1^{commit}") || return 1
  [ "$base" != "$commit" ] && git merge-base --is-ancestor "$base" "$commit"
}

live=$(fetch "https://api.${network}.burnt.com/cosmos/base/tendermint/v1beta1/node_info" |
  jq -r '.application_version.version // empty') || live=""
major=$(sed -nE 's/^v?([0-9]+)\..*/\1/p' <<<"$live")

if [ -n "$major" ]; then
  # The upgrade before the live one covers a rebuild of the live version and a
  # patch for an older line.
  for upgrade in "v$major" "v$((major - 1))"; do
    recommended=$(fetch "https://raw.githubusercontent.com/burnt-labs/${network}/main/releases/${upgrade}.json" |
      jq -r '.binaries[]' | sed -nE 's#.*/releases/download/([^/]+)/.*#\1#p' | sort -u) || recommended=""
    if [ -n "$recommended" ] && [ "$(wc -l <<<"$recommended")" -eq 1 ] && usable "$recommended"; then
      echo "$network runs $live, recommended for $upgrade: $recommended" >&2
      echo "$recommended"
      exit 0
    fi
  done
fi

fallback=$(git describe --tags --abbrev=0 --match 'v[0-9]*' --exclude '*-*' "${commit}^")
echo "::warning::Could not read the version deployed on $network; the changelog starts at the last final release, $fallback. Check it before publishing." >&2
echo "$fallback"
