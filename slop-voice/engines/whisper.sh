#!/usr/bin/env bash
# Builds whisper.cpp's server, which transcribes, and puts it in the directory
# given, or where Slop Voice looks. It needs Docker and curl to build, and the
# Vulkan loader (libvulkan.so.1) to run, on the CPU too.
#
#   ./whisper.sh [DIRECTORY]
#
# It compiles with every core, or JOBS of them.
#
# The version is pinned here. Before an upgrade, run the accuracy test.
set -euo pipefail

VERSION=1.9.6
SHA256=7ab15dc88022d2425ad94dcffd8abbf1b6d7018089b4e48d6b40780738e0b445

if [[ "$(uname -sm)" != "Linux x86_64" ]]; then
  echo "whisper.sh: only for Linux on x86-64 so far" >&2
  exit 1
fi
to="${1:-${XDG_DATA_HOME:-${HOME}/.local/share}/slop-voice/engines}"
mkdir -p "${to}"
to="$(cd "${to}" && pwd)"
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# In the same place, so that each file is moved in whole.
tmp="$(mktemp -d "${to}/.whisper.XXXXXX")"
trap 'rm -rf "${tmp}"' EXIT

mkdir "${tmp}/context" "${tmp}/made"
curl --proto '=https' --tlsv1.2 -fsSL -o "${tmp}/context/whisper.tgz" \
  "https://github.com/ggml-org/whisper.cpp/archive/refs/tags/v${VERSION}.tar.gz"
echo "${SHA256}  ${tmp}/context/whisper.tgz" | sha256sum --check --quiet
cp "${here}/vulkan_cards.c" "${tmp}/context/"
docker build --build-arg "JOBS=${JOBS:-$(nproc)}" --file "${here}/whisper.Dockerfile" --output "${tmp}/made" "${tmp}/context"

mv "${tmp}/made/whisper-LICENSE" "${tmp}/made/vulkan_cards" "${tmp}/made/whisper-server" "${to}/"
echo "Installed whisper-server ${VERSION} in ${to}"
