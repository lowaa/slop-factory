#!/usr/bin/env bash
# Serves the test page for a phone, until Ctrl-C: Slop Voice's own server and
# browser client. It needs the repo's root `npm ci`. Everything it writes is in
# a temporary directory.
#
# It hears and speaks with the models that Slop Voice has installed on this
# machine, which is what tells whether a reply can be talked over. Without them
# speech is a tone, and any loud sound is speech. It never writes down what is
# said, only how long it was.
#
#   ./phone.sh https://<machine>.<tailnet>.ts.net:8445
#       behind Tailscale Serve (slop-voice/docs/deployment.md)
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

data="${XDG_DATA_HOME:-${HOME}/.local/share}/slop-voice"
hears=scripted speaks=scripted
if [[ -x "${data}/engines/slop-voice-onnx" ]]; then
  [[ -d "${data}/models/silero-vad" && -d "${data}/models/smart-turn" ]] && hears=real
  [[ -d "${data}/models/kokoro" ]] && speaks=real
fi
echo "speech detection: ${hears}, voice: ${speaks}" >&2

npm run --silent build -- --outDir "${tmp}/page" --logLevel warn
# By its full path from here, which is how CI knows that a change to the
# server needs this directory's tests (dev-tools/ci/affected.sh).
(cd ../../slop-voice && go build -o "${tmp}/slop-voice-test" ./cmd/slop-voice-test)
{
  echo "listen: ${LISTEN:-127.0.0.1:7441}"
  echo "allowed_origins:"
  for origin in "$@"; do echo "  - ${origin}"; done
  cat << YAML
selected: {transcription: scripted, synthesis: ${speaks}, speech_detection: ${hears}, turn_detection: ${hears}}
transcription: {scripted: {adapter: scripted, model: none}}
YAML
  if [[ ${speaks} == real ]]; then
    echo "synthesis: {real: {adapter: kokoro, model: kokoro, voices: [bf_emma]}}"
  else
    echo "synthesis: {scripted: {adapter: scripted, model: none, voices: [low, high]}}"
  fi
  if [[ ${hears} == real ]]; then
    echo "speech_detection: {real: {adapter: silero, model: silero-vad}}"
    echo "turn_detection: {real: {adapter: smart-turn, model: smart-turn}}"
  else
    echo "speech_detection: {scripted: {adapter: scripted, model: none}}"
    echo "turn_detection: {scripted: {adapter: scripted, model: none}}"
  fi
} > "${tmp}/config.yaml"
# Ctrl-C reaches the server too, and this waits for it to stop.
trap : INT
# Beside the real service, whose commands use a socket in the usual directory.
XDG_RUNTIME_DIR="${tmp}/run" "${tmp}/slop-voice-test" --config "${tmp}/config.yaml" --page "${tmp}/page"
