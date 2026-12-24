#!/usr/bin/env bash
# The installed service: the real slop-voice under a real systemd user
# manager, called from its own machine and from another one, which are
# containers on a network that leads nowhere else. Arguments go to the test
# binary, e.g. -test.run TestLifecycle. It needs only Go and Docker.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=SCRIPTDIR/../../../dev-tools/reap/reap_lib.sh
. "${here}/../../../dev-tools/reap/reap_lib.sh"

self="$(reap_self_container)"
prefix=slop-voice-install
project="$(reap_compose_project "${prefix}" "${self}")"
bin="$(mktemp -d)"
# shellcheck disable=SC2329 # run by the EXIT trap
cleanup() {
  reap_compose_down "${project}"
  rm -rf "${bin}"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
reap_compose "${prefix}" "${project}" "${self}"

docker build --quiet --label "${REAP_COMPOSE_LABEL}=${project}" --tag "${project}" "${here}" > /dev/null &
image=$!
(cd "${here}/../.." && CGO_ENABLED=0 go build -o "${bin}/slop-voice" ./cmd/slop-voice)
(cd "${here}" && CGO_ENABLED=0 go test -c -o "${bin}/install.test" .)
wait "${image}"
# mktemp's directory is the caller's alone, and the containers' user isn't.
chmod 0755 "${bin}"

docker network create --internal --label "${REAP_COMPOSE_LABEL}=${project}" "${project}" > /dev/null
# systemd needs its own writable cgroup tree and mounts. That is less than
# --privileged, which would also hand it the host's devices. NET_ADMIN is for
# the address that turns up late.
voice="$(docker run --detach --label "${REAP_COMPOSE_LABEL}=${project}" --network "${project}" --network-alias voice \
  --cgroupns private --cap-add SYS_ADMIN --cap-add NET_ADMIN --security-opt writable-cgroups=true \
  --security-opt seccomp=unconfined --security-opt apparmor=unconfined \
  --tmpfs /run --tmpfs /run/lock --tmpfs /tmp \
  --volume "${bin}:/e2e:ro" "${project}")"
desk="$(docker run --detach --label "${REAP_COMPOSE_LABEL}=${project}" --network "${project}" --init --user ada \
  --volume "${bin}:/e2e:ro" "${project}" sleep infinity)"

# Waits for the boot to end. "degraded" is fine: a unit the container can't
# run failed, and the tests need only the user manager.
state="$(timeout 60 docker exec "${voice}" sh -c \
  'until [ -S /run/systemd/private ]; do sleep 0.1; done; systemctl is-system-running --wait' || true)"
if ! docker exec "${voice}" systemctl is-active --quiet user@1000.service; then
  echo "run.sh: the user manager didn't start (system ${state:-not up})" >&2
  docker exec "${voice}" journalctl --no-pager -n 80 >&2 || docker logs "${voice}" >&2
  exit 1
fi

VOICE="${voice}" DESK="${desk}" "${bin}/install.test" -test.v -test.timeout 5m "$@"
