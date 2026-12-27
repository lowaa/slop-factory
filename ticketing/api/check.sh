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

cd "${here}"
base="$(../../dev-tools/ci/schema_base.sh)"
if ! git cat-file -e "${base}:./buf.yaml" 2> /dev/null; then
  echo "api/check.sh: no schema at ${base} to compare with: this branch adds it" >&2
  exit 0
fi
mkdir "${tmp}/base"
git archive "${base}" . | tar -x -C "${tmp}/base"
"${here}/../../slop-bot/webapi/buf.sh" breaking "${here}" --against "${tmp}/base"
