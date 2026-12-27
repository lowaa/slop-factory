#!/usr/bin/env bash
# Runs a command with a network of its own, which reaches only itself:
#
#   own_network.sh <command> [args...]
#
# For browser tests that need no more than this machine. Chromium drops every
# connection it has, those to localhost too, whenever an interface comes or
# goes, and each Docker network another run on the machine starts is one: pages
# then fail to load their modules, or never get ready. No switch turns it off.
#
# Where a user may not make a network (macOS, some CI machines) the command
# runs on the machine's.
set -euo pipefail

(($#)) || {
  echo "usage: $0 <command> [args...]" >&2
  exit 2
}

# The caller stays who they are, so what the command writes is theirs.
own=(unshare --user --map-current-user --keep-caps --net)
# With nothing but a loopback, Chromium tells its pages that they are offline:
# a second interface, on an address kept for documentation, leads nowhere.
# shellcheck disable=SC2016 # expanded by the shell inside
up='ip link set lo up && ip link add online type dummy &&
  ip addr add 192.0.2.1/24 dev online && ip link set online up && exec "$@"'
if "${own[@]}" sh -c "${up}" sh true 2> /dev/null; then
  exec "${own[@]}" sh -c "${up}" sh "$@"
fi
exec "$@"
