#!/usr/bin/env bash
# verdict.sh: ci-ok's verdict on a run, from the results of the jobs it needs.
# Exits 0 when every job passed, or was skipped as unaffected; 1, naming the
# others, when not. The changes job decides what is skipped, so it must pass.
#
# Environment: NEEDS (the needs context as JSON), and GITHUB_STEP_SUMMARY,
# where the verdict goes too when set.
set -euo pipefail

[[ -n "${NEEDS:-}" ]] || {
  echo "usage: NEEDS=<json> verdict.sh" >&2
  exit 2
}

bad="$(jq -r '
  to_entries[]
  | select(.value.result != "success" and (.key == "changes" or .value.result != "skipped"))
  | "- \(.key): \(.value.result)"
' <<< "${NEEDS}")"
[[ -n "${bad}" ]] || exit 0

printf 'Failed:\n%s\n' "${bad}" >&2
# An annotation is one line: newlines escaped.
echo "::error title=Failed::${bad//$'\n'/%0A}"
[[ -z "${GITHUB_STEP_SUMMARY:-}" ]] || printf '### Failed\n\n%s\n' "${bad}" >> "${GITHUB_STEP_SUMMARY}"
exit 1
