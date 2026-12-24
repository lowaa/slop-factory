#!/usr/bin/env bash
# Builds slop-voice-onnx, the process that runs ONNX models, and puts it with
# the ONNX Runtime it needs in the directory given, or where Slop Voice looks.
# It needs Go, a C compiler and curl.
#
#   ./onnx.sh [DIRECTORY]
#
# SLOP_VOICE_DOWNLOADS=<directory> keeps the download there, for CI's cache.
#
# The version is pinned here, and goes with onnxruntime_go's in go.mod: a newer
# onnxruntime_go refuses this library. ONNX Runtime 1.29 and later report usage
# to Microsoft by default on Linux, and 1.28.0 has no code for it. Before an
# upgrade, see that the test in cmd/slop-voice-onnx still finds no connection
# and no file, and time Kokoro again: 1.28.0 is slow with 8-bit models.
set -euo pipefail

VERSION=1.28.0
SHA256=a3e1b79d7bb1bf09696ce675f49e4064e6c81f6202b8225624fff0e93f8d6407

if [[ "$(uname -sm)" != "Linux x86_64" ]]; then
  echo "onnx.sh: only for Linux on x86-64 so far" >&2
  exit 1
fi
to="${1:-${XDG_DATA_HOME:-${HOME}/.local/share}/slop-voice/engines}"
mkdir -p "${to}"
to="$(cd "${to}" && pwd)"
cd "$(dirname "${BASH_SOURCE[0]}")/.."
# In the same place, so that each file is moved in whole.
tmp="$(mktemp -d "${to}/.onnx.XXXXXX")"
trap 'rm -rf "${tmp}"' EXIT

name="onnxruntime-linux-x64-${VERSION}"
kept="${SLOP_VOICE_DOWNLOADS:+${SLOP_VOICE_DOWNLOADS}/${name}.tgz}"
if [[ -n "${kept}" && -f "${kept}" ]]; then
  cp "${kept}" "${tmp}/ort.tgz"
else
  curl --proto '=https' --tlsv1.2 -fsSL -o "${tmp}/ort.tgz" \
    "https://github.com/microsoft/onnxruntime/releases/download/v${VERSION}/${name}.tgz"
fi
echo "${SHA256}  ${tmp}/ort.tgz" | sha256sum --check --quiet
if [[ -n "${kept}" && ! -f "${kept}" ]]; then
  mkdir -p "${SLOP_VOICE_DOWNLOADS}"
  cp "${tmp}/ort.tgz" "${kept}"
fi
mkdir "${tmp}/ort"
tar -xzf "${tmp}/ort.tgz" -C "${tmp}/ort" --strip-components=1
CGO_ENABLED=1 go build -trimpath -o "${tmp}/slop-voice-onnx" ./cmd/slop-voice-onnx

mv "${tmp}/ort/LICENSE" "${to}/onnxruntime-LICENSE"
mv "${tmp}/ort/ThirdPartyNotices.txt" "${to}/onnxruntime-ThirdPartyNotices.txt"
mv "${tmp}/ort/lib/libonnxruntime.so.${VERSION}" "${to}/libonnxruntime.so"
mv "${tmp}/slop-voice-onnx" "${to}/slop-voice-onnx"
echo "Installed slop-voice-onnx with ONNX Runtime ${VERSION} in ${to}"
