# shellcheck shell=bash
# Runs a command in a session of its own, and kills whatever is left in that
# session when the caller is done with it, however it got there. Sourced by
# mutation_lib.sh, after go-quality's scripts/mutation.sh (its #7).
#
# Why: gremlins kills a timed-out mutant's process group, but a SIGKILL of
# gremlins itself (the cap's, or a runner's) leaves every test binary it
# started running on, and a test can start a group of its own. Those
# orphans held the caller's lock (`flock LOCK mutation.sh`) on a shared
# machine and kept loading it for minutes. A process that makes a session
# of its own (a daemonised tmux server) still escapes the cleanup, but holds
# no lock: nothing started here inherits a file descriptor past stderr.
#
# setsid(1), ps(1) and pkill(1) are util-linux and procps: Linux. Without
# setsid the command runs as before, without the cleanup, and says so.

MUTATION_SESSION=""
MUTATION_SESSION_REAPED=""
MUTATION_PENDING_SIGNAL=""

# mutation_session_signals exit|defer: what HUP, INT and TERM do. Exit runs
# the caller's EXIT trap, which kills the session; deferred, the last one
# is kept in MUTATION_PENDING_SIGNAL, for the moment a session is starting
# and its id isn't known yet.
mutation_session_signals() {
  local sig code
  for sig in HUP:129 INT:130 TERM:143; do
    code="${sig#*:}"
    # shellcheck disable=SC2064 # the code is fixed when the trap is set
    if [[ "$1" == exit ]]; then
      trap "exit ${code}" "${sig%:*}"
    else
      trap "MUTATION_PENDING_SIGNAL=${code}" "${sig%:*}"
    fi
  done
}

# mutation_session_running: something in the session is still alive.
# Zombies have exited and hold nothing; their reaper may not be us.
mutation_session_running() {
  local stat
  while read -r stat; do
    [[ "${stat}" == Z* ]] || return 0
  done < <(ps -s "${MUTATION_SESSION}" -o stat= 2> /dev/null || true)
  return 1
}

# mutation_session_kill: SIGKILL everything left in the session, and wait
# (up to 10s) until it has gone.
mutation_session_kill() {
  [[ -n "${MUTATION_SESSION}" ]] || return 0
  # Until it is reaped, the leader may not have called setsid yet, and so be
  # in no session of its own. Once reaped, its pid may be another's.
  [[ -n "${MUTATION_SESSION_REAPED}" ]] || kill -KILL "${MUTATION_SESSION}" 2> /dev/null || true
  local _
  for _ in {1..100}; do
    if ! mutation_session_running; then
      MUTATION_SESSION=""
      return 0
    fi
    pkill -KILL -s "${MUTATION_SESSION}" 2> /dev/null || true
    sleep 0.1
  done
  echo "mutation.sh: processes in session ${MUTATION_SESSION} survived SIGKILL" >&2
  MUTATION_SESSION=""
}

# mutation_session LOG COMMAND...: COMMAND as the leader of a new session,
# stdin from /dev/null, stdout and stderr appended to LOG; waits for it,
# kills what it left behind, and returns its status. The caller sets the
# traps (mutation_session_signals exit, and mutation_session_kill on EXIT).
mutation_session() {
  local log="$1" rc=0
  shift
  if ! command -v setsid > /dev/null; then
    echo "mutation.sh: no setsid(1): processes a run leaves behind are not cleaned up" >&2
    "$@" < /dev/null >> "${log}" 2>&1
    return
  fi
  # A signal before MUTATION_SESSION is set would leave nothing to kill.
  mutation_session_signals defer
  (
    for fd in /proc/"${BASHPID}"/fd/*; do
      fd="${fd##*/}"
      if ((fd > 2)); then
        exec {fd}>&-
      fi
    done
    # Not a process group leader, as this shell runs without job control,
    # so setsid makes the session without forking: its pid stays ${!}.
    exec setsid "$@"
  ) < /dev/null >> "${log}" 2>&1 &
  MUTATION_SESSION=$! MUTATION_SESSION_REAPED=""
  mutation_session_signals exit
  [[ -z "${MUTATION_PENDING_SIGNAL}" ]] || exit "${MUTATION_PENDING_SIGNAL}"
  wait "${MUTATION_SESSION}" || rc=$?
  MUTATION_SESSION_REAPED=1
  mutation_session_kill
  return "${rc}"
}
