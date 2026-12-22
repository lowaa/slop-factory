#!/usr/bin/env bash
# The API's schema held to its rules: it lints, the committed Go is what it
# generates, and nothing in it breaks a client built from main. quality.sh
# runs it.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "${tmp}"' EXIT

# Generated aside, so a check never changes the checkout.
"${here}/generate.sh" "${tmp}"
if ! diff -r --exclude=.gitattributes "${tmp}/gen" "${here}/gen"; then
  echo "ticketing/api/gen isn't what api/proto generates: run ticketing/api/generate.sh" >&2
  exit 1
fi

# CI's checkout is one commit deep and has no main to compare with.
cd "${here}"
git rev-parse --verify --quiet origin/main > /dev/null ||
  git fetch --quiet --depth=1 origin main:refs/remotes/origin/main
# A branch behind main lacks what main has since added, which isn't a break.
base="$(git merge-base origin/main HEAD 2> /dev/null || echo origin/main)"
if ! git cat-file -e "${base}:./buf.yaml" 2> /dev/null; then
  echo "api/check.sh: no schema at ${base} to compare with: this branch adds it" >&2
  exit 0
fi
mkdir "${tmp}/base"
git archive "${base}" . | tar -x -C "${tmp}/base"
"${here}/../../slop-bot/webapi/buf.sh" breaking "${here}" --against "${tmp}/base"
