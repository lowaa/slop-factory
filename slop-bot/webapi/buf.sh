#!/usr/bin/env bash
# The buf that package-lock.json pins, run in this directory. It installs
# outside the worktree: Vite would resolve a second Protobuf runtime from a
# webapi/node_modules (docs/web.md, "Regenerate bindings").
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")"

lock="$(cksum package-lock.json | cut -d' ' -f1)"
tools="${XDG_CACHE_HOME:-${HOME}/.cache}/slop-bot-buf/${lock}"
if [[ ! -x "${tools}/node_modules/.bin/buf" ]]; then
  mkdir -p "$(dirname "${tools}")"
  # Installed aside and moved into place, so a run beside this one never
  # finds half of it.
  tmp="$(mktemp -d "${tools}.XXXXXX")"
  trap 'rm -rf "${tmp}"' EXIT
  cp package.json package-lock.json "${tmp}/"
  npm --prefix "${tmp}" ci --ignore-scripts --no-audit --no-fund >&2
  [[ -d "${tools}" ]] || mv "${tmp}" "${tools}"
fi
# protoc-gen-es is beside it, for templates that generate TypeScript.
PATH="${tools}/node_modules/.bin:${PATH}" "${tools}/node_modules/.bin/buf" "$@"
