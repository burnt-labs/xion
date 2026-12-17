#!/usr/bin/env bash
# Stage libwasmvm from the resolved wasmvm module when the module ships it.
# The private security forks (wasmvm_priv) ship the static libraries as
# <lib>.xz inside internal/api; public wasmvm does not, so a public build
# exits 3 and the caller downloads the library from the public release. A
# build whose go.mod pulls private forks never exits 3: it stages the library
# from the module or fails.
#
# usage: stage-private-libwasmvm.sh <lib file name> <destination dir>
set -euo pipefail

lib="${1:?library file name, e.g. libwasmvm_muslc.x86_64.a}"
dest="${2:?destination directory}"

# A go.mod that pulls the private forks (modules named *_priv or *_private, the
# same test as verify-private-build.sh and the private-go-modules action) must
# stage libwasmvm from the module. Failing to (missing credentials, a wasmvm
# module without <lib>.xz) is an error: falling back to the public download
# would link the public, unpatched library into a private build.
private_mods="$(cat go.mod e2e_tests/go.mod 2>/dev/null \
  | grep -oE 'github\.com/burnt-labs/[A-Za-z0-9._-]*(_priv|_private)\b' \
  | sort -u | paste -sd' ' - || true)"
not_applicable() {
  if [ -n "${private_mods}" ]; then
    echo "error: go.mod pulls private modules (${private_mods}) but $1;" \
      "refusing to fall back to the public libwasmvm" >&2
    exit 1
  fi
  exit 3
}

modpath="$(go list -m -f '{{.Path}}' all 2>/dev/null \
  | grep -E '^github\.com/CosmWasm/wasmvm(/v[0-9]+)?$' | head -1 || true)"
[ -n "${modpath}" ] || not_applicable "the wasmvm module could not be resolved"
dir="$(go mod download -json "${modpath}" | sed -n 's/^[[:space:]]*"Dir": *"\(.*\)",\{0,1\}$/\1/p' | head -1)"
[ -n "${dir}" ] || not_applicable "${modpath} could not be downloaded"
src="${dir}/internal/api/${lib}"
[ -f "${src}.xz" ] || not_applicable "${modpath} (${dir}) does not ship internal/api/${lib}.xz"

mkdir -p "${dest}"
unxz -c "${src}.xz" > "${dest}/${lib}"
# Marker so the generic download step knows the library is already in place.
touch "${dest}/.libwasmvm-from-module"
# The linker also finds the library through the module's own -L path.
chmod -R u+w "${dir}" 2>/dev/null || true
cp "${dest}/${lib}" "${src}" 2>/dev/null || true
echo "staged ${lib} from ${modpath} (${dir})"
