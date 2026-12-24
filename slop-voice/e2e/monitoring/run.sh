#!/usr/bin/env bash
# The Grafana dashboard and the scrape example, against the real thing: a real
# VictoriaMetrics scrapes slop-voice-test as a browser talks to it, and a real
# Grafana shows the dashboard, imported by hand. By hand is also how this runs:
# CI checks only that what the dashboard asks for is exported.
#
# SCREENSHOTS=<dir> keeps pictures of the dashboard there. REAL_CARDS=1 shows
# this machine's graphics cards in place of made-up ones. Arguments go to
# `node --test`. It needs the same as ../test.sh.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=SCRIPTDIR/../../../dev-tools/reap/reap_lib.sh
. "${here}/../../../dev-tools/reap/reap_lib.sh"

self="$(reap_self_container)"
prefix=slop-voice-monitoring
project="$(reap_compose_project "${prefix}" "${self}")"
SCRAPE="$(mktemp -d)"
# shellcheck disable=SC2329 # run by the EXIT trap
cleanup() {
  reap_compose_down "${project}"
  rm -rf "${SCRAPE}"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
reap_compose "${prefix}" "${project}" "${self}"

# Ports that are free now. They are asked for together, so that they differ.
read -r METRICS_PORT GRAFANA_PORT VOICE_METRICS_PORT < <(node -e '
  const servers = [0, 0, 0].map(() => require("node:net").createServer().listen(0, "127.0.0.1"));
  Promise.all(servers.map(s => new Promise(done => s.once("listening", done)))).then(() => {
    console.log(servers.map(s => s.address().port).join(" "));
    for (const s of servers) s.close();
  });')
export SCRAPE METRICS_PORT GRAFANA_PORT VOICE_METRICS_PORT

# The example as it ships, but for the port, and for how long a test can wait.
sed -e "s/127\.0\.0\.1:7442/127.0.0.1:${VOICE_METRICS_PORT}/" -e 's/scrape_interval: 15s/scrape_interval: 1s/' \
  "${here}/../../deploy/monitoring/scrape.yaml" > "${SCRAPE}/scrape.yaml"
grep -q "127.0.0.1:${VOICE_METRICS_PORT}" "${SCRAPE}/scrape.yaml"
# mktemp's directory is the caller's alone, and the container's user isn't.
chmod 0755 "${SCRAPE}"

docker compose --project-name "${project}" --file "${here}/compose.yaml" up --detach --quiet-pull
cd "${here}/.."
npm run --silent build -- --logLevel warn
node --experimental-strip-types --test "$@" monitoring/dashboard.e2e.ts
