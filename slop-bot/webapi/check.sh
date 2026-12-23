#!/usr/bin/env bash
# The control API's schema (slopbot.v1) held to its rules: it lints, the
# committed Go and TypeScript are what it generates, and nothing in it breaks a
# client built
# from main. quality.sh runs it.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")"
control=(--path proto/slopbot/v1 --path proto/slopbot/controltest)

./buf.sh lint

tmp="$(mktemp -d)"
trap 'rm -rf "${tmp}"' EXIT

# Generated aside, so a check never changes the checkout.
sed "s|out: ../internal/api/gen|out: ${tmp}/gen|" buf.gen.control.yaml > "${tmp}/gen.yaml"
./buf.sh generate --template "${tmp}/gen.yaml" "${control[@]}"
if ! diff -r --exclude=.gitattributes "${tmp}/gen" ../internal/api/gen; then
  echo "slop-bot/internal/api/gen isn't what webapi/proto generates: run webapi/generate.sh" >&2
  exit 1
fi
sed "s|out: gen|out: ${tmp}/ts|" buf.gen.kanban.yaml > "${tmp}/ts.yaml"
./buf.sh generate --template "${tmp}/ts.yaml" --path proto/slopbot/v1
if ! diff -r "${tmp}/ts/slopbot/v1" gen/slopbot/v1; then
  echo "slop-bot/webapi/gen/slopbot/v1 isn't what webapi/proto generates: run webapi/generate.sh" >&2
  exit 1
fi

# CI's checkout is one commit deep and has no main to compare with.
git rev-parse --verify --quiet origin/main > /dev/null ||
  git fetch --quiet --depth=1 origin main:refs/remotes/origin/main
# A branch behind main lacks what main has since added, which isn't a break.
base="$(git merge-base origin/main HEAD 2> /dev/null || echo origin/main)"
mkdir "${tmp}/base"
git archive "${base}" . | tar -x -C "${tmp}/base"
# Always there: without it the archive is empty, and nothing would be compared.
[[ -f "${tmp}/base/buf.yaml" ]] || {
  echo "webapi/check.sh: no schema at ${base} to compare with" >&2
  exit 1
}
if [[ -d "${tmp}/base/proto/slopbot/v1" ]]; then
  ./buf.sh breaking --against "${tmp}/base"
fi
