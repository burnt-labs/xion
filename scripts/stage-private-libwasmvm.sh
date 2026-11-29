#!/usr/bin/env bash
# Stage libwasmvm from the resolved wasmvm module when the module ships it.
# The private security forks (wasmvm_priv) ship the static libraries as
# <lib>.xz inside internal/api; public wasmvm does not, so a public build
# exits 3 and the caller downloads the library from the public release.
#
# usage: stage-private-libwasmvm.sh <lib file name> <destination dir>
set -euo pipefail

lib="${1:?library file name, e.g. libwasmvm_muslc.x86_64.a}"
dest="${2:?destination directory}"

# The marker only means "the library was staged by this run". Clear it first so a
# marker left by an earlier private build cannot make a public rebuild in the same
# working tree skip the public download (exit 3 below leaves it absent).
rm -f "${dest}/.libwasmvm-from-module"

modpath="$(go list -m -f '{{.Path}}' all 2>/dev/null \
  | grep -E '^github\.com/CosmWasm/wasmvm(/v[0-9]+)?$' | head -1 || true)"
[ -n "${modpath}" ] || exit 3
dir="$(go mod download -json "${modpath}" | sed -n 's/^[[:space:]]*"Dir": *"\(.*\)",\{0,1\}$/\1/p' | head -1)"
[ -n "${dir}" ] || exit 3
src="${dir}/internal/api/${lib}"
[ -f "${src}.xz" ] || exit 3

mkdir -p "${dest}"
unxz -c "${src}.xz" > "${dest}/${lib}"
# Marker so the generic download step knows the library is already in place.
touch "${dest}/.libwasmvm-from-module"
# The linker also finds the library through the module's own -L path.
chmod -R u+w "${dir}" 2>/dev/null || true
cp "${dest}/${lib}" "${src}" 2>/dev/null || true
echo "staged ${lib} from ${modpath} (${dir})"
