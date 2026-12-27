# shellcheck shell=bash
# Loaded by shellspec before every spec (.shellspec's --require).
#
# stub_setup: a scratch module and stubs for `go` and the linter on PATH,
# and for `gofmt` in go's GOROOT, with another on PATH. Each stub appends its arguments, one call a line, to
# $STUB_LOG, recording the environment test_go promises to set:
#   STUB_LINT_EXIT     what the linter exits with (default 0)
#   STUB_GOFMT_OUTPUT  what gofmt -l prints (default empty)
#   STUB_GOFMT_EXIT    what gofmt exits with (default 0)
#   STUB_GOROOT_EXIT   what go env GOROOT exits with (default 0)
#   STUB_VET_EXIT      what go vet exits with (default 0)
#   STUB_GO_TEST_EXIT  what go test exits with (default 0)
stub_setup() {
  SCRATCH="$(mktemp -d)"
  mkdir -p "${SCRATCH}/repo/proj" "${SCRATCH}/bin" "${SCRATCH}/goroot/bin"
  STUB_LOG="${SCRATCH}/log"
  : > "${STUB_LOG}"
  export STUB_LOG STUB_LINT_EXIT=0 STUB_GOFMT_OUTPUT='' STUB_GOFMT_EXIT=0 \
    STUB_VET_EXIT=0 STUB_GO_TEST_EXIT=0 \
    STUB_GOROOT="${SCRATCH}/goroot" STUB_GOROOT_EXIT=0
  cat > "${SCRATCH}/bin/go" << 'EOF'
#!/usr/bin/env bash
if [[ "$*" == 'env GOROOT' ]]; then
  echo "${STUB_GOROOT}"
  exit "${STUB_GOROOT_EXIT}"
fi
echo "go $* GOWORK=${GOWORK-unset} GOOS=${GOOS-unset} GORACE=${GORACE-unset}" >> "${STUB_LOG}"
case "$1" in
  vet) exit "${STUB_VET_EXIT}" ;;
  test) exit "${STUB_GO_TEST_EXIT}" ;;
esac
EOF
  cat > "${SCRATCH}/bin/gofmt" << 'EOF'
#!/usr/bin/env bash
echo "PATH's gofmt $*" >> "${STUB_LOG}"
EOF
  cat > "${SCRATCH}/goroot/bin/gofmt" << 'EOF'
#!/usr/bin/env bash
echo "gofmt $* GOWORK=${GOWORK-unset}" >> "${STUB_LOG}"
printf '%s' "${STUB_GOFMT_OUTPUT}"
exit "${STUB_GOFMT_EXIT}"
EOF
  cat > "${SCRATCH}/bin/lint.sh" << 'EOF'
#!/usr/bin/env bash
echo "lint $* GOWORK=${GOWORK-unset}" >> "${STUB_LOG}"
exit "${STUB_LINT_EXIT}"
EOF
  chmod +x "${SCRATCH}/bin/go" "${SCRATCH}/bin/gofmt" "${SCRATCH}/bin/lint.sh" \
    "${SCRATCH}/goroot/bin/gofmt"
  PATH="${SCRATCH}/bin:${PATH}"
  export TEST_GO_LINT="${SCRATCH}/bin/lint.sh"
  unset GOWORK GOOS GORACE SKIP_GO_TESTS
}

stub_cleanup() { rm -rf "${SCRATCH}"; }

# calls PREFIX: the logged calls that start with PREFIX.
calls() {
  grep -e "^$1" "${STUB_LOG}" || true
}
