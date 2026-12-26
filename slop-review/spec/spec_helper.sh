# shellcheck shell=bash
# Loaded by shellspec before every spec (.shellspec's --require).

# The scripts under test, copied into scratch checkouts.
REVIEW_SH="${SHELLSPEC_PROJECT_ROOT}/review.sh"
BENCH_SH="${SHELLSPEC_PROJECT_ROOT}/bench.sh"
export REVIEW_SH BENCH_SH

# checkout_setup: a scratch git checkout ($MAIN) with review.sh at
# slop-review/review.sh, a linked worktree of it ($LINKED), and a `go` stub
# on PATH whose `go tool -n` names a reviewer that writes its arguments, one
# a line, to $REVIEWER_ARGS.
checkout_setup() {
  SCRATCH="$(cd "$(mktemp -d)" && pwd -P)"
  MAIN="${SCRATCH}/main"
  LINKED="${SCRATCH}/linked"
  REVIEWER_ARGS="${SCRATCH}/reviewer.args"
  REVIEWER_STUB="${SCRATCH}/reviewer"
  export REVIEWER_ARGS REVIEWER_STUB
  mkdir -p "${MAIN}/slop-review" "${SCRATCH}/bin"
  cp "${REVIEW_SH}" "${MAIN}/slop-review/review.sh"
  printf '.env\n' > "${MAIN}/.gitignore"
  git -C "${MAIN}" init -q -b main
  git -C "${MAIN}" add .
  git -C "${MAIN}" -c user.name=spec -c user.email=spec@example.com commit -q -m init
  git -C "${MAIN}" worktree add -q "${LINKED}"

  cat > "${SCRATCH}/bin/go" << 'EOF'
#!/usr/bin/env bash
case "$*" in
  "tool -n "*) echo "${REVIEWER_STUB}" ;;
  "env GOROOT") echo /stub/goroot ;;
  *) exit 1 ;;
esac
EOF
  cat > "${REVIEWER_STUB}" << 'EOF'
#!/usr/bin/env bash
printf '%s\n' "$@" > "${REVIEWER_ARGS}"
printf '%s\n' "${PATH%%:*}" > "${REVIEWER_ARGS}.path"
EOF
  chmod +x "${SCRATCH}/bin/go" "${REVIEWER_STUB}"
  PATH="${SCRATCH}/bin:${PATH}"
}

checkout_cleanup() {
  rm -rf "${SCRATCH}"
}

# reviewer_args: what review.sh ran the reviewer with.
reviewer_args() {
  cat "${REVIEWER_ARGS}"
}

# reviewer_first_path: the first directory on the reviewer's PATH.
reviewer_first_path() {
  cat "${REVIEWER_ARGS}.path"
}

# env_file_args: just its --env-file arguments.
env_file_args() {
  grep -e '^--env-file' "${REVIEWER_ARGS}" || true
}

# built_checkout_setup: a scratch git checkout ($MAIN) with review.sh and
# bench.sh over a module whose two commands, built by the real go, report
# their PID on the fifo $STARTED, then on SIGTERM write $STOPPED.
built_checkout_setup() {
  SCRATCH="$(cd "$(mktemp -d)" && pwd -P)"
  MAIN="${SCRATCH}/main"
  STARTED="${SCRATCH}/started"
  STOPPED="${SCRATCH}/stopped"
  export STARTED STOPPED
  mkfifo "${STARTED}"
  mkdir -p "${MAIN}/slop-review/cmd/slop-review" "${MAIN}/slop-review/cmd/slop-review-bench"
  cp "${REVIEW_SH}" "${BENCH_SH}" "${MAIN}/slop-review/"
  cat > "${MAIN}/slop-review/go.mod" << 'EOF'
module github.com/lowaa/slop-factory/slop-review

go 1.27

tool (
	github.com/lowaa/slop-factory/slop-review/cmd/slop-review
	github.com/lowaa/slop-factory/slop-review/cmd/slop-review-bench
)
EOF
  cat > "${MAIN}/slop-review/cmd/slop-review/main.go" << 'EOF'
package main

import (
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

func main() {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM)
	if err := os.WriteFile(os.Getenv("STARTED"), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
		panic(err)
	}
	select {
	case <-stop:
		_ = os.WriteFile(os.Getenv("STOPPED"), []byte("stopped\n"), 0o600)
	case <-time.After(time.Minute): // so a failing spec leaves nothing running
	}
}
EOF
  cp "${MAIN}/slop-review/cmd/slop-review/main.go" "${MAIN}/slop-review/cmd/slop-review-bench/main.go"
  git -C "${MAIN}" init -q -b main
  git -C "${MAIN}" add .
  git -C "${MAIN}" -c user.name=spec -c user.email=spec@example.com commit -q -m init
}

# terminate_once_started <script>: runs it, sends its PID a SIGTERM once the
# command it runs is up, and prints what that command left behind.
terminate_once_started() {
  local pid command_pid
  "$1" > /dev/null &
  pid=$!
  read -r command_pid < "${STARTED}"
  kill -TERM "${pid}"
  wait "${pid}"
  cat "${STOPPED}" 2> /dev/null || {
    echo "still running"
    kill -KILL "${command_pid}"
  }
}
