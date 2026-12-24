# A machine with systemd as PID 1 and one user, whose user manager runs from
# boot (linger). run.sh mounts what it tests at /e2e.
FROM debian:trixie-slim@sha256:faa19aad47c2bab02ff384beff2e98af8a452d6a089015a639b502e123d48979
RUN apt-get update \
  && apt-get install -y --no-install-recommends systemd dbus-user-session libpam-systemd iproute2 \
  && rm -rf /var/lib/apt/lists/* \
  && useradd --create-home --uid 1000 ada \
  && mkdir -p /var/lib/systemd/linger \
  && touch /var/lib/systemd/linger/ada
# The host's, or of no use here.
RUN systemctl mask systemd-udevd.service systemd-udevd-kernel.socket systemd-udevd-control.socket \
  systemd-modules-load.service systemd-sysctl.service systemd-networkd.service systemd-timesyncd.service \
  systemd-logind-varlink.socket getty.target console-getty.service
STOPSIGNAL SIGRTMIN+3
CMD ["/lib/systemd/systemd"]
