#!/usr/bin/env bash
# Builds transcribe-host, which transcribes with transcribe.cpp, and puts it in the
# directory given, or where Slop Voice looks. It needs Docker and curl to build, and the
# Vulkan loader (libvulkan.so.1) to run, on the CPU too.
#
#   ./transcribe.sh [DIRECTORY]
#
# It compiles with every core, or JOBS of them.
#
# The version is pinned here. Before an upgrade, run the accuracy tests: internal/transcribecpp
# also goes by how this version works out how sure it is.
set -euo pipefail

VERSION=0.6.0
SHA256=ae169b69f2406878d61401c2779f7ba33e7de9328b6703362add4aabfcb28253

if [[ "$(uname -sm)" != "Linux x86_64" ]]; then
  echo "transcribe.sh: only for Linux on x86-64 so far" >&2
  exit 1
fi
to="${1:-${XDG_DATA_HOME:-${HOME}/.local/share}/slop-voice/engines}"
mkdir -p "${to}"
to="$(cd "${to}" && pwd)"
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# In the same place, so that each file is moved in whole.
tmp="$(mktemp -d "${to}/.transcribe.XXXXXX")"
trap 'rm -rf "${tmp}"' EXIT

mkdir "${tmp}/context" "${tmp}/made"
curl --proto '=https' --tlsv1.2 -fsSL -o "${tmp}/context/transcribe.tgz" \
  "https://github.com/handy-computer/transcribe.cpp/archive/refs/tags/v${VERSION}.tar.gz"
echo "${SHA256}  ${tmp}/context/transcribe.tgz" | sha256sum --check --quiet
cp "${here}/transcribe_host.c" "${tmp}/context/"
docker build --build-arg "JOBS=${JOBS:-$(nproc)}" --file "${here}/transcribe.Dockerfile" --output "${tmp}/made" "${tmp}/context"

mv "${tmp}/made/transcribe-LICENSES.txt" "${tmp}/made/transcribe-host" "${to}/"
echo "Installed transcribe-host with transcribe.cpp ${VERSION} in ${to}"
