#!/usr/bin/env bash
#
# Checks every require of one in-repo Go module by another (slop-bot on
# ticketing, say). Builds through the root go.work never read these pins.
# A GOWORK=off build does, and the mutation runs need one
# (dev-tools/mutation/README.md). So a pin has to name a commit whose copy
# of the module is the one in the repo. Otherwise that build quietly tests
# against old code.
#
#   dev-tools/lint/gopins.sh
#
# Prints a finding a line, for ratchet.sh ("<consumer>/go.mod <rule>
# <module>"), and the details on stderr:
#
#   stale-pin           the pinned commit's copy of the module differs from
#                       the working tree's (tracked and untracked files)
#   unreachable-pin     the pinned commit isn't in HEAD's history, so the
#                       module proxy may not be able to fetch it once merged
#   bad-pseudo-version  the version isn't a pseudo-version, or its timestamp
#                       isn't the commit's, which the go command rejects
#   replace             a replace directive for it, which go.work makes
#                       redundant and GOWORK=off builds would honour
#
# Needs git history back to the pins (CI's lint job fetches it all) and the
# go command (`go work edit` and `go mod edit` only, so it works offline).
set -euo pipefail
export LC_ALL=C
# shellcheck source=SCRIPTDIR/../require_bash.sh
. "$(dirname "${BASH_SOURCE[0]}")/../require_bash.sh"
shopt -s inherit_errexit

LINT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# LINT_REPO: the tests check a scratch repo.
REPO="$(cd "${LINT_REPO:-${LINT_DIR}/../..}" && pwd)"
cd "${REPO}"

(($# == 0)) || {
  echo "usage: gopins.sh" >&2
  exit 2
}

declare -A DIR_OF=() # module path -> its directory, relative to the repo
while IFS= read -r dir; do
  dir="${dir#./}"
  path="$(go mod edit -json "${dir}/go.mod" | jq -r .Module.Path)"
  DIR_OF["${path}"]="${dir}"
done < <(go work edit -json go.work | jq -r '.Use[].DiskPath')

problem() { # problem CONSUMER_DIR RULE MODULE DETAIL...
  echo "$1/go.mod $2 $3"
  shift 3
  printf '  %s\n' "$@" >&2
}

# pin_problems CONSUMER_DIR MODULE VERSION: what is wrong with that pin.
pin_problems() {
  local consumer="$1" module="$2" version="$3" dir="${DIR_OF[$2]}"
  local fix="fix: commit and push the change to ${dir}, then in ${consumer}: GOWORK=off go get ${module}@<that commit>"
  local stamp hash commit when
  # vX.Y.Z-[pre.0.]yyyymmddhhmmss-abcdefabcdef, in each of its three forms.
  if [[ ! "${version}" =~ -(0\.)?([0-9]{14})-([0-9a-f]{12})$ ]]; then
    problem "${consumer}" bad-pseudo-version "${module}" "${consumer}/go.mod: ${module} ${version} is not a pseudo-version" "${fix}"
    return
  fi
  stamp="${BASH_REMATCH[2]}" hash="${BASH_REMATCH[3]}"
  if ! commit="$(git rev-parse -q --verify "${hash}^{commit}")" || ! git merge-base --is-ancestor "${commit}" HEAD; then
    problem "${consumer}" unreachable-pin "${module}" "${consumer}/go.mod: ${module} ${version}: commit ${hash} is not in HEAD's history" "${fix}"
    return
  fi
  when="$(TZ=UTC git show -s --format=%cd --date=format-local:%Y%m%d%H%M%S "${commit}")"
  [[ "${when}" == "${stamp}" ]] ||
    problem "${consumer}" bad-pseudo-version "${module}" "${consumer}/go.mod: ${module} ${version}: commit ${hash} is from ${when}, not ${stamp}" "${fix}"

  # The module as GOWORK=off gets it: its directory at the commit, less any
  # module nested in it, which the module's zip leaves out.
  local spec=("${dir}") other list changed=()
  for other in "${DIR_OF[@]}"; do
    [[ "${other}" != "${dir}/"* ]] || spec+=(":(exclude)${other}")
  done
  # Through a variable, not a process substitution, so a git failure fails
  # the run rather than reading as no change.
  list="$(
    git diff --name-only "${commit}" -- "${spec[@]}"
    git ls-files --others --exclude-standard -- "${spec[@]}"
  )"
  [[ -z "${list}" ]] || mapfile -t changed <<< "${list}"
  ((${#changed[@]} == 0)) ||
    problem "${consumer}" stale-pin "${module}" "${consumer}/go.mod: ${module} ${version}: ${dir} has changed since ${hash}:" \
      "${changed[@]}" "${fix}"
}

for consumer in $(printf '%s\n' "${DIR_OF[@]}" | sort); do
  mod="$(go mod edit -json "${consumer}/go.mod")"
  while read -r module version; do
    [[ -n "${DIR_OF[${module}]:-}" ]] || continue
    pin_problems "${consumer}" "${module}" "${version}"
  done < <(jq -r '.Require[]? | "\(.Path) \(.Version)"' <<< "${mod}")
  while read -r module; do
    [[ -n "${DIR_OF[${module}]:-}" ]] || continue
    problem "${consumer}" replace "${module}" "${consumer}/go.mod: replaces ${module}; go.work resolves it, so drop the replace"
  done < <(jq -r '.Replace[]?.Old.Path' <<< "${mod}")
done
