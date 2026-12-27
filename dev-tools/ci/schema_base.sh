#!/usr/bin/env bash
# Print the commit an API's schema is compared with, for each api's check.sh:
# where the change left main. A branch behind main lacks what main has since
# added, which isn't a break.
set -euo pipefail

# CI's checkout is one commit deep and has no main to compare with.
git rev-parse --verify --quiet origin/main > /dev/null ||
  git fetch --quiet --depth=1 origin main:refs/remotes/origin/main
if git merge-base origin/main HEAD 2> /dev/null; then exit 0; fi

# That deep, there is no merge base either. A pull request's run checks out
# its merge into main, whose first parent is the main it was merged with. Read
# from the commit itself: git hides the parents a shallow checkout lacks.
commit="$(git cat-file commit HEAD)"
merge=$'^tree [0-9a-f]+\nparent ([0-9a-f]+)\nparent '
if [[ "${GITHUB_EVENT_NAME:-}" == pull_request && "${commit}" =~ ${merge} ]]; then
  base="${BASH_REMATCH[1]}"
  git cat-file -e "${base}^{commit}" 2> /dev/null ||
    git fetch --quiet --no-tags --depth=1 origin "${base}"
  echo "${base}"
  exit 0
fi

echo "schema_base.sh: no merge base with main: comparing with its newest commit" >&2
git rev-parse origin/main
