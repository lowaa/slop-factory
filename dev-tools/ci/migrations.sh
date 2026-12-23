#!/usr/bin/env bash
# migrations.sh [DIR...]: checks each goose migrations directory (default:
# state.db's and tickets.db's) for two migrations with one number, and for a
# LATEST that doesn't name the last migration.
#
# Two pull requests that each add the next migration both pass alone and
# merge without a conflict, and main then fails in every test that opens the
# database, far from the cause. LATEST, one line naming the last migration,
# makes the second of them conflict in git instead; this makes CI say so
# first, in plain words, when a merge got past that.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
dirs=("$@")
((${#dirs[@]})) || dirs=("${root}/slop-bot/internal/state/migrations" "${root}/ticketing/local/migrations")

# listed DIR: its .sql files' names, by number.
listed() {
  local files
  shopt -s nullglob
  files=("$1"/*.sql)
  shopt -u nullglob
  ((${#files[@]})) || return 0
  printf '%s\n' "${files[@]##*/}" | sort -t_ -k1,1n -k2
}

# check DIR: prints each problem, one a line; returns 1 if there were any.
check() {
  local dir="$1" f base num last="" latest bad=0
  local -A seen=()
  local dups=()
  [[ -d "${dir}" ]] || {
    echo "${dir}: not a directory"
    return 1
  }
  # Sorted by number, so the last one read is the latest.
  while IFS= read -r f; do
    base="${f%.sql}"
    if [[ ! "${base}" =~ ^([0-9]+)_[^/]+$ ]]; then
      echo "${dir}/${f}: a migration is named <number>_<name>.sql"
      bad=1
      continue
    fi
    num=$((10#${BASH_REMATCH[1]}))
    if [[ -n "${seen[${num}]:-}" ]]; then
      dups+=("${seen[${num}]}.sql and ${f}")
    fi
    seen[${num}]="${base}"
    last="${base}"
  done < <(listed "${dir}")

  # The next free number is past the last, whichever of a pair is yours.
  for f in "${dups[@]}"; do
    printf '%s: %s have the same number: renumber yours to the next free one, %05d, and name it in LATEST\n' \
      "${dir}" "${f}" $((10#${last%%_*} + 1))
    bad=1
  done

  [[ -n "${last}" ]] || {
    echo "${dir}: no migrations"
    return 1
  }
  if [[ ! -f "${dir}/LATEST" ]]; then
    echo "${dir}/LATEST: missing: it holds one line, the last migration's name without .sql (${last})"
    bad=1
  else
    latest="$(tr -d '[:space:]' < "${dir}/LATEST")"
    [[ "${latest}" == "${last}" ]] || {
      echo "${dir}/LATEST: says '${latest}', but the last migration is ${last}.sql: write ${last} there"
      bad=1
    }
  fi
  return "${bad}"
}

failed=0
for d in "${dirs[@]}"; do
  out="$(check "${d}")" || failed=1
  # Paths relative to the repo, as a reader would type them.
  [[ -z "${out}" ]] || echo "${out//"${root}/"/}" >&2
done
((failed == 0)) || {
  echo "migrations.sh: take the next free number just before merging; see CONTRIBUTING.md" >&2
  exit 1
}
