#!/usr/bin/env bash
# Regenerates the API's Go (gen) and its browser client
# (js-components/voice/src/gen) from its schema (proto), under the repo's
# root or the directory given.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
root="$(cd "${here}/../.." && pwd)"
buf="${here}/../../slop-bot/webapi/buf.sh"
"${buf}" lint "${here}"
"${buf}" generate "${here}" --template "${here}/buf.gen.yaml" -o "${1:-${root}}"
