# shellcheck shell=bash

Describe 'docker_lib.sh'
  Include "${SHELLSPEC_PROJECT_ROOT}/docker_lib.sh"

  setup() {
    STUB_DIR="$(mktemp -d)"
    export STUB_DIR DOCKER_BUILD_BACKOFF=0
    mkdir -p "${STUB_DIR}/bin"
    # Logs each call; fails while the call names a library in STUB_FAIL.
    cat > "${STUB_DIR}/bin/docker" << 'STUB'
#!/usr/bin/env bash
echo "docker $*" >> "${STUB_DIR}/calls"
for lib in ${STUB_FAIL:-}; do
  [[ "$*" != *"LIBRARY=${lib} "* ]] || exit 1
done
STUB
    chmod +x "${STUB_DIR}/bin/docker"
    PATH="${STUB_DIR}/bin:${PATH}"
  }
  cleanup() { rm -rf "${STUB_DIR}"; }
  BeforeEach setup
  AfterEach cleanup
  calls() { cat "${STUB_DIR}/calls"; }

  It 'builds once, with the first library, when that works'
    When call docker_build -f Dockerfile .
    The status should be success
    The result of function calls should eq 'docker build --build-arg LIBRARY=mirror.gcr.io/library -f Dockerfile .'
  End

  It 'moves on to the next library when a build fails'
    export STUB_FAIL='mirror.gcr.io/library'
    When call docker_build -f Dockerfile .
    The status should be success
    The stderr should include "mirror.gcr.io/library's images (attempt 1/3)"
    The result of function calls should eq 'docker build --build-arg LIBRARY=mirror.gcr.io/library -f Dockerfile .
docker build --build-arg LIBRARY=public.ecr.aws/docker/library -f Dockerfile .'
  End

  It 'fails once every library has failed'
    export STUB_FAIL='mirror.gcr.io/library public.ecr.aws/docker/library docker.io/library'
    When call docker_build -f Dockerfile .
    The status should be failure
    The stderr should include '(attempt 3/3)'
    The lines of result of function calls should eq 3
  End
End
