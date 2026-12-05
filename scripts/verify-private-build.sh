#!/usr/bin/env bash
# Check that a binary built from a go.mod that pulls the private burnt-labs
# forks (modules named *_priv or *_private) really contains them. Does nothing
# for a public build, so the same workflow runs in xion and xion_private.
#
# When .github/private-checksums.txt exists (security/* branches only) it lists
# "<lib file> <sha256>" pairs for the unpacked libwasmvm static libraries, which
# are verified against the wasmvm module's <lib>.xz.
#
# usage: verify-private-build.sh <xiond binary>
set -euo pipefail

binary="${1:?path to the xiond binary}"
mods="$(cat go.mod e2e_tests/go.mod 2>/dev/null \
  | grep -oE 'github\.com/burnt-labs/[A-Za-z0-9._-]*(_priv|_private)\b' | sort -u || true)"
if [ -z "${mods}" ]; then
  echo "public build: no private modules to verify"
  exit 0
fi

version="$(mktemp)"
trap 'rm -f "${version}"' EXIT
"${binary}" version --long | tee "${version}"
for m in ${mods}; do
  grep -q "${m}" "${version}" || { echo "::error::${binary} was not built against ${m}"; exit 1; }
done

# The path alone proves nothing about which revision was built. Every private
# replace in go.mod must show up in the binary's build dependencies with its
# exact version ("<module> => <private module>@<version>"). Handles both the
# single-line and the block form of replace. `version --long` ends with a blank
# line, hence the NF guard before indexing from the end.
replaced="$(awk '
  { for (i = 1; i < NF; i++) if ($i == "=>" && $(i+1) ~ /^github\.com\/burnt-labs\/[A-Za-z0-9._-]*(_priv|_private)(\/|$)/) print $(i+1), $(i+2) }
' go.mod)"
while read -r path ver; do
  [ -n "${path}" ] || continue
  awk -v want="${path}@${ver}" 'NF >= 2 && $(NF-1) == "=>" && $NF == want { found = 1 } END { exit !found }' "${version}" || { echo "::error::${binary} was not built against ${path}@${ver}"; exit 1; }
done <<< "${replaced}"

sums=".github/private-checksums.txt"
if [ -f "${sums}" ]; then
  modpath="$(go list -m -f '{{.Path}}' all | grep -E '^github\.com/CosmWasm/wasmvm(/v[0-9]+)?$' | head -1)"
  dir="$(go mod download -json "${modpath}" | sed -n 's/^[[:space:]]*"Dir": *"\(.*\)",\{0,1\}$/\1/p' | head -1)"
  while read -r lib sum; do
    [ -n "${lib}" ] || continue
    actual="$(unxz -c "${dir}/internal/api/${lib}.xz" | sha256sum | cut -d' ' -f1)"
    [ "${actual}" = "${sum}" ] || { echo "::error::${lib} checksum ${actual} does not match ${sum}"; exit 1; }
  done < "${sums}"
fi
echo "private build verified: ${mods//$'\n'/ }"
