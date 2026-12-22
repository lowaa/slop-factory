#!/usr/bin/env bash
# Regenerates the API's Go (gen) from its schema (proto).
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
buf="${here}/../../slop-bot/webapi/buf.sh"
"${buf}" lint "${here}"
"${buf}" generate "${here}" --template "${here}/buf.gen.yaml" -o "${1:-${here}}"
