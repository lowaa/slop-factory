# shellcheck shell=bash
# shellspec's DSL reads as commands and assignments to shellcheck.
# shellcheck disable=SC1007,SC2034,SC2215,SC2288

Describe 'own_network.sh'
  no_namespaces() { ! unshare --user --map-current-user --keep-caps --net ip link add online type dummy 2> /dev/null; }
  # The namespace's interfaces that are up, one a line.
  interfaces() { ./browser/own_network.sh ip -o link show up | cut -d ' ' -f 2 | sort; }
  online() { ./browser/own_network.sh node browser/cli.mjs eval about:blank navigator.onLine; }
  # A stub unshare that is refused, as on a machine that allows none.
  refused() {
    STUBS="$(mktemp -d)"
    printf '#!/bin/sh\nexit 1\n' > "${STUBS}/unshare"
    chmod +x "${STUBS}/unshare"
  }
  forget() { rm -rf "${STUBS}"; }

  It 'says how it is used'
    When run script ./browser/own_network.sh
    The status should eq 2
    The stderr should include 'usage:'
  End

  It 'passes the arguments and the exit code through'
    # shellcheck disable=SC2016
    When run script ./browser/own_network.sh sh -c 'printf "%s|" "$@"; exit 7' sh 'a b' '*'
    The status should eq 7
    The output should eq 'a b|*|'
  End

  It 'keeps the user'
    When run script ./browser/own_network.sh id -u
    The output should eq "$(id -u)"
  End

  It 'has a loopback and one interface more, whatever the machine has'
    Skip if 'this machine allows no network namespaces' no_namespaces
    When call interfaces
    The output should eq "lo:
online:"
  End

  It 'leaves a browser online'
    When call online
    The status should be success
    The output should include 'true'
    The stderr should include 'Chromium'
  End

  Describe 'where no network can be made'
    BeforeEach refused
    AfterEach forget

    It 'runs the command on the machine'
      When run env PATH="${STUBS}:${PATH}" ./browser/own_network.sh echo ran
      The status should be success
      The output should eq 'ran'
    End
  End
End
