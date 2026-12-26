#!/usr/bin/env bash
# Scores slop-review configurations against a benchmark case -- a real
# change from this repo with known bugs planted in it. Builds the current
# slop-review first, so it always benchmarks the working tree.
#
#   bench.sh --case=bench/cases/<name>/case.json --runs=3
#   bench.sh --case=... --variant='single=' --variant='all=--persona=all'
#   bench.sh --case=... --variant='openrouter=--provider=openrouter' --variant='chatgpt=--provider=chatgpt'
#
# Needs each variant's provider set up, as review.sh does: OPENROUTER_API_KEY
# for openrouter, a Sign in with ChatGPT login in pi for chatgpt.
# Prints one JSON object on stdout; .markdown is the human-readable table.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SOURCE_REPO="$(git -C "$SCRIPT_DIR" rev-parse --show-toplevel)"

# The binaries carry no VCS stamp, so a run that reports is told its version:
# what `go build` would stamp, dirty if anything in the repository is.
if [[ -z "${SLOP_REVIEW_TOOL_VERSION:-}" ]]; then
  SLOP_REVIEW_TOOL_VERSION="$(git -C "$SCRIPT_DIR" rev-parse HEAD)"
  SLOP_REVIEW_TOOL_VERSION_DIRTY=false
  if [[ -n "$(git -C "$SOURCE_REPO" status --porcelain)" ]]; then
    SLOP_REVIEW_TOOL_VERSION_DIRTY=true
  fi
  export SLOP_REVIEW_TOOL_VERSION SLOP_REVIEW_TOOL_VERSION_DIRTY
fi

cd "$SCRIPT_DIR"
# Exec'd from Go's build cache, not through `go run`, for the reason
# review.sh gives: a SIGTERM must reach the benchmark. PATH as there too.
MODULE=github.com/lowaa/slop-factory/slop-review
REVIEWER="$(go tool -n "$MODULE/cmd/slop-review")"
BENCH="$(go tool -n "$MODULE/cmd/slop-review-bench")"
GOROOT_DIR="$(go env GOROOT)"
export PATH="$GOROOT_DIR/bin:$PATH"
exec "$BENCH" \
  --slop-review-bin="$REVIEWER" \
  --persona-dir="$SCRIPT_DIR/personas" \
  --source-repo="$SOURCE_REPO" \
  "$@"
