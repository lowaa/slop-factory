# shellcheck shell=bash
# Loaded by shellspec before every spec (.shellspec's --require).

# DEV_SH is the script under test; a negative run points it at a
# deliberately broken copy.
DEV_SH="${DEV_SH:-${SHELLSPEC_PROJECT_ROOT}/dev.sh}"
export DEV_SH
