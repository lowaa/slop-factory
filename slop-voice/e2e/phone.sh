#!/usr/bin/env bash
# Serves the test page for a phone, until Ctrl-C: Slop Voice's own server and
# browser client, with tones for a speech model. It needs the repo's root
# `npm ci`. Everything it writes is in a temporary directory.
#
#   ./phone.sh https://<machine>.<tailnet>.ts.net:8443
#       behind Tailscale Serve (slop-voice/README.md, "On a phone")
#   LISTEN=0.0.0.0:7441 ./phone.sh http://<this machine's address>:7441
#       straight over the Wi-Fi, where a browser gives it no microphone
#
# Each argument is an address the page is opened at.
set -euo pipefail

if ((! $#)); then
  echo "usage: [LISTEN=127.0.0.1:7441] $0 <address the page is opened at>..." >&2
  exit 2
fi
cd "$(dirname "${BASH_SOURCE[0]}")"
tmp="$(mktemp -d)"
trap 'rm -rf "${tmp}"' EXIT

npm run --silent build -- --outDir "${tmp}/page" --logLevel warn
# By its full path from here, which is how CI knows that a change to the
# server needs this directory's tests (dev-tools/ci/affected.sh).
(cd ../../slop-voice && go build -o "${tmp}/slop-voice-test" ./cmd/slop-voice-test)
{
  echo "listen: ${LISTEN:-127.0.0.1:7441}"
  echo "allowed_origins:"
  for origin in "$@"; do echo "  - ${origin}"; done
  cat << 'YAML'
selected: {transcription: scripted, synthesis: scripted}
transcription: {scripted: {adapter: scripted, model: none}}
synthesis: {scripted: {adapter: scripted, model: none, voices: [low, high]}}
YAML
} > "${tmp}/config.yaml"
# Ctrl-C reaches the server too, and this waits for it to stop.
trap : INT
# Beside the real service, whose commands use a socket in the usual directory.
XDG_RUNTIME_DIR="${tmp}/run" "${tmp}/slop-voice-test" --config "${tmp}/config.yaml" --page "${tmp}/page"
