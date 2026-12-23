#!/usr/bin/env bash
# Regenerates the control API's Go (internal/api/gen), and the kanban page's
# TypeScript (webapi/gen/slopbot/v1), from its schema.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")"
./buf.sh lint
./buf.sh generate --template buf.gen.control.yaml --path proto/slopbot/v1 --path proto/slopbot/controltest
./buf.sh generate --template buf.gen.kanban.yaml --path proto/slopbot/v1
