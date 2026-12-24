#!/usr/bin/env bash
# The API's schema held to its rules: it lints, the committed Go and
# TypeScript are what it generates, and nothing in it breaks a client built
# from main. quality.sh runs it.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
root="$(cd "${here}/../.." && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "${tmp}"' EXIT

# Generated aside, so a check never changes the checkout.
"${here}/generate.sh" "${tmp}"
for gen in slop-voice/api/gen js-components/voice/src/gen; do
  if ! diff -r --exclude=.gitattributes "${tmp}/${gen}" "${root}/${gen}"; then
    echo "${gen} isn't what slop-voice/api/proto generates: run slop-voice/api/generate.sh" >&2
    exit 1
  fi
done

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
