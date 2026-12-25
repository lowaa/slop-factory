# shellcheck shell=bash
# The environment of the suite's -race runs, sourced by test.sh and
# quality.sh. tier1/Dockerfile sets the same two for the container's.

# The race detector sleeps a second at every process exit by default; the
# suite re-runs its own test binary as fake agents and hooks, so each pays it.
export GORACE="${GORACE:-atexit_sleep_ms=0}"

# SQLite itself, C translated to Go, is built without race instrumentation
# (and the pointer checks that come with it): instrumented, it was most of the
# suite's CPU time. Its driver, database/sql and all of our own code stay
# instrumented, so a race in how we use it is still reported; only one inside
# the library wouldn't be.
GOFLAGS="$(go env GOFLAGS)"
export GOFLAGS="${GOFLAGS:+${GOFLAGS} }-gcflags=modernc.org/sqlite/lib=-race=false"
