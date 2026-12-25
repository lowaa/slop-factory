#!/usr/bin/env bash
# migrations.sh [DIR...]: checks each goose migrations directory (default:
# state.db's and tickets.db's) for two migrations with one number, for a number
# left out, for a LATEST that doesn't name the last migration, and for a
# migration that moves rows without a test that upgrades a database holding some.
#
# A database that has run the migration after a gap refuses the missing one
# when it comes, so a gap must never reach main.
#
# Two pull requests that each add the next migration both pass alone and
# merge without a conflict, and main then fails in every test that opens the
# database, far from the cause. LATEST, one line naming the last migration,
# makes the second of them conflict in git instead; this makes CI say so
# first, in plain words, when a merge got past that.
#
# Rows a migration drops are gone from the user's database for good, and a test
# on a fresh database can't tell. So each migration N that copies rows or renames
# a table needs a test beside the migrations' own package (DIR/..) that starts
# from migrationsUpTo(t, N-1). That is all this can see: that the test puts rows
# in each table moved, and looks for them afterwards, is the reviewer's to check.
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

# moves_rows FILE: whether its Up part copies rows from a table (INSERT or
# REPLACE ... SELECT, CREATE TABLE ... AS SELECT) or renames one. The Down part
# doesn't count: no upgrade runs it.
moves_rows() {
  awk '
    /^-- \+goose Down/ { exit }
    { sub(/--.*/, ""); sql = sql " " tolower($0) }
    END {
      gsub(/[ \t\r]+/, " ", sql)
      n = split(sql, stmts, ";")
      for (i = 1; i <= n; i++) {
        s = stmts[i]
        if (s ~ /^ ?(with .*)?(insert|replace) .*[ )(]select[ *(]/) exit 0
        if (s ~ /^ ?create (temp |temporary )?table .* as ?[( ](select|with)[ *(]/) exit 0
        if (s ~ /^ ?alter table .* rename to /) exit 0
      }
      exit 1
    }' "$1"
}

# upgrade_tested DIR N: whether a test under DIR/.. starts from migration N.
# A call commented out doesn't count.
upgrade_tested() {
  grep -rqE --include='*_test.go' "^([^/]|/[^/])*[mM]igrationsUpTo\([A-Za-z_]+, *$2\)" "$1/.."
}

# check DIR: prints each problem, one a line; returns 1 if there were any.
check() {
  local dir="$1" f base num last="" lastnum="" latest bad=0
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
    elif [[ -n "${lastnum}" ]] && ((num != lastnum + 1)); then
      printf '%s: %s follows %s.sql: %05d is missing: take the next free number, or merge the pull request that has it first\n' \
        "${dir}" "${f}" "${last}" $((lastnum + 1))
      bad=1
    fi
    if ((num > 1)) && moves_rows "${dir}/${f}" && ! upgrade_tested "${dir}" $((num - 1)); then
      printf '%s/%s: moves rows, but no test upgrades a database that has some: add one that starts from migrationsUpTo(t, %d), puts rows in each table moved, and finds them all after the upgrade\n' \
        "${dir}" "${f}" $((num - 1))
      bad=1
    fi
    seen[${num}]="${base}"
    last="${base}" lastnum="${num}"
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
  echo "migrations.sh: see CONTRIBUTING.md, Database migrations; take the next free number just before merging" >&2
  exit 1
}
