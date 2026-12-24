# Tier 1's image: Go, git and tmux, which the unit and e2e suites shell out
# to, and slop-bot's source. ../tier1.sh runs it with no network. The suite
# runs as an unprivileged user, as the daemon does; the one test that needs
# a second uid (control's peer-uid check) runs as root.
#
# Build context is the repo root: slop-bot depends on harness and ticketing
# through go.work, not tagged releases, so their source has to be in the
# context.
# Docker Official Images from whichever registry serves them
# (dev-tools/ci/docker_lib.sh's docker_build picks LIBRARY): each refuses
# anonymous pulls from CI's shared addresses at times.
ARG LIBRARY=mirror.gcr.io/library
FROM ${LIBRARY}/golang:1.27.5-bookworm AS test

# gcc comes with the golang image (for -race); procps because tests signal
# and inspect processes.
RUN apt-get update \
  && apt-get install -y --no-install-recommends git tmux procps ca-certificates \
  && rm -rf /var/lib/apt/lists/* \
  && useradd --create-home --uid 1000 bot \
  && mkdir -p /srv /gopath /gocache \
  && chown bot:bot /srv /gopath /gocache
# One cache for the unprivileged and the root run; made writable for both
# below.
# GORACE as test.sh sets it: the suite re-runs its own test binary as fake
# agents and hooks, and under -race each of their exits would sleep a second.
ENV GOPATH=/gopath \
    GOCACHE=/gocache \
    GORACE=atexit_sleep_ms=0 \
    GOTOOLCHAIN=local \
    GIT_CONFIG_GLOBAL=/etc/slop-bot-gitconfig
# Tests commit, and no identity comes from a home directory.
RUN git config --file /etc/slop-bot-gitconfig user.name tier1 \
  && git config --file /etc/slop-bot-gitconfig user.email tier1@example.invalid \
  && git config --file /etc/slop-bot-gitconfig init.defaultBranch main \
  && git config --file /etc/slop-bot-gitconfig safe.directory '*'
USER bot
WORKDIR /srv

COPY --chown=bot:bot ticketing/go.mod ticketing/go.sum ./ticketing/
COPY --chown=bot:bot harness/go.mod harness/go.sum ./harness/
COPY --chown=bot:bot slop-bot/go.mod slop-bot/go.sum ./slop-bot/
COPY --chown=bot:bot slop-tickets/go.mod slop-tickets/go.sum ./slop-tickets/
# A workspace of just the modules slop-bot uses, rather than the repo-level
# go.work, whose other entries aren't in this context. slop-tickets is apart:
# slop-bot's tests run it, and slop-bot isn't built with it.
RUN go work init ./slop-bot ./harness ./ticketing && go work use ./slop-tickets && test -f go.work \
  && (cd slop-bot && go mod download) && (cd slop-tickets && go mod download)

COPY --chown=bot:bot ticketing ./ticketing
COPY --chown=bot:bot harness ./harness
COPY --chown=bot:bot slop-tickets ./slop-tickets
COPY --chown=bot:bot slop-bot ./slop-bot
WORKDIR /srv/slop-bot

# Compiled while there is a network, so the run, which has none, only links.
RUN go test -race -count=1 -run '^$' ./... ../harness/... \
  && go build -o /dev/null ../slop-tickets/cmd/slop-tickets \
  && chmod -R a+rwX /gopath /gocache

# GOPROXY=off: a module the build somehow lacks fails at once in the
# offline run, instead of waiting on a proxy it cannot reach.
ENV GOPROXY=off \
    GOFLAGS=-mod=readonly
CMD ["go", "test", "-race", "-count=1", "./...", "../harness/..."]
