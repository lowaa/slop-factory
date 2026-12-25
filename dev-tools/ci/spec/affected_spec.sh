# shellcheck shell=bash

Describe 'affected.sh'
  BeforeEach 'scratch_setup'
  AfterEach 'scratch_cleanup'

  Describe 'Go dependencies'
    It 'selects a library and its dependants, transitively'
      change lib-a/a.go
      When run affected lib-a lib-b app web/ui own
      The status should be success
      The output should eq 'lib-a
lib-b
app'
    End

    It 'does not select the library when its dependant changes'
      change lib-b/b.go
      When run affected lib-a lib-b app
      The output should eq 'lib-b
app'
    End

    It 'selects just an app that nothing depends on'
      change app/main.go
      When run affected lib-a lib-b app
      The output should eq 'app'
    End

    It 'follows a module file change like any other'
      change lib-a/go.mod
      When run affected lib-b app solo
      The output should eq 'lib-b
app'
    End
  End

  Describe 'npm workspaces'
    It 'selects the workspaces that depend on a changed one'
      change web/kit/index.ts
      When run affected web/ui web/kit lib-a
      The output should eq 'web/ui
web/kit'
    End

    It 'does not select what a changed workspace depends on'
      change web/ui/index.ts
      When run affected web/ui web/kit
      The output should eq 'web/ui'
    End

    Describe
      Parameters
        package.json
        package-lock.json
      End
      It "runs everything when the root $1 changes"
        change "$1"
        When run affected lib-a web/kit
        The output should eq 'lib-a
web/kit'
        The stderr should include "$1 is shared"
      End
    End
  End

  Describe 'shared paths'
    Describe
      Parameters
        .github/workflows/ci.yml
        .github/actions/setup/action.yml
        go.work
        go.work.sum
        bats/lint.bats
        dev-tools/lint/go.sh
        dev-tools/anything/deep/file.txt
        stylelint.config.mjs
        .gitignore
      End
      It "runs everything when $1 changes"
        change "$1"
        When run affected lib-a solo
        The output should eq 'lib-a
solo'
        The stderr should include "$1 is shared: everything"
      End
    End

    Describe
      Parameters
        README.md
        LICENSE
        CHANGELOG.md
      End
      It "selects nothing when the root $1 changes"
        change "$1"
        When run affected lib-a solo web/ui
        The output should eq ''
      End
    End

    # joined: the affected projects on one line, for Parameters.
    joined() { affected "$@" | paste -sd, -; }
    Describe
      Parameters
        app/README.md app
        app/docs/guide.md app
        lib-a/NOTES.md lib-a,lib-b,app
      End
      It "treats $1 as part of its project, because tests read Markdown"
        change "$1"
        When run joined lib-a lib-b app solo
        The output should eq "$2"
      End
    End
  End

  Describe 'Dockerfile COPY dependencies'
    It 'selects the project that copies a root path in'
      change shared-data/cases.json
      When run affected lib-a app own solo
      The output should eq 'app'
    End

    It 'does not make a project built from its own directory depend on everything'
      change lib-a/a.go
      When run affected own
      The output should eq ''
    End

    It 'still selects that project for its own files'
      change own/main.txt
      When run affected own app
      The output should eq 'own'
    End
  End

  Describe 'script ../ references'
    It 'selects the project whose test.sh reads a file outside it'
      change fixtures/thing.json
      When run affected lib-a solo app
      The output should eq 'solo'
    End
  End

  Describe 'repo-wide suites'
    It 'selects dev-tools when a project test.sh changes'
      change lib-a/test.sh
      When run affected dev-tools lib-a solo
      The output should eq 'dev-tools
lib-a'
    End

    It 'selects dev-tools when a Python file changes'
      change solo/tool.py
      When run affected dev-tools
      The output should eq 'dev-tools'
    End

    It "selects dev-tools when a .bats file changes: reap's suites read them all"
      change solo/solo.bats
      When run affected dev-tools solo
      The output should eq 'dev-tools
solo'
    End

    It 'does not select dev-tools for an unrelated change'
      change lib-a/a.go
      When run affected dev-tools
      The output should eq ''
    End

    It 'selects slop-bot/web-kanban when the shared hostile-input corpus changes'
      change js-components/ui/src/markdown_view/hostile_inputs.json
      When run affected slop-bot/web-kanban
      The output should eq 'slop-bot/web-kanban'
    End

    It 'selects slop-bot/web-kanban when the web-console theme key file changes'
      change slop-bot/web-console/src/theme.ts
      When run affected slop-bot/web-kanban
      The output should eq 'slop-bot/web-kanban'
    End

    It 'does not select slop-bot/web-kanban for an unrelated change'
      change lib-a/a.go
      When run affected slop-bot/web-kanban
      The output should eq ''
    End
  End

  Describe 'renames'
    It 'counts both sides of a move between projects'
      rename app/main.go solo/main.go
      When run affected app solo lib-b web/ui
      The output should eq 'app
solo'
    End
  End

  Describe 'output'
    It 'prints a JSON array with --json'
      change lib-a/a.go
      When run affected --json lib-a lib-b app solo
      The output should eq '["lib-a","lib-b","app"]'
    End

    It 'prints [] when nothing is affected'
      change README.md
      When run affected --json lib-a
      The output should eq '[]'
    End

    It 'prints nothing without --json when nothing is affected'
      change README.md
      When run affected lib-a
      The output should eq ''
    End

    It 'considers only the projects it is given'
      change lib-a/a.go
      When run affected --json lib-b
      The output should eq '["lib-b"]'
    End

    It 'prints exactly the given projects when everything runs'
      change go.work
      When run affected --json solo lib-a
      The output should eq '["solo","lib-a"]'
      The stderr should include 'shared'
    End

    It 'strips a trailing slash from a project'
      change lib-a/a.go
      When run affected --json lib-a/
      The output should eq '["lib-a"]'
    End
  End

  Describe 'without projects'
    It 'picks from the go.work modules, npm workspaces and projects.txt'
      change lib-a/a.go web/kit/index.ts own/main.txt solo/main.txt
      When run affected
      The output should eq 'app
lib-a
lib-b
own
solo
web/kit
web/ui'
    End

    It 'prints every known project when everything runs'
      change go.work
      When run affected
      The output should eq 'app
dev-tools
dev-tools/quality
lib-a
lib-b
own
slop-bot/web-kanban
solo
web/kit
web/ui'
      The stderr should include 'shared'
    End
  End

  Describe '--codeql'
    It 'gives go for a Go-only change'
      change lib-a/a.go
      When run affected --codeql
      The output should eq '["go"]'
    End

    It 'gives go for a module file change'
      change lib-a/go.mod
      When run affected --codeql
      The output should eq '["go"]'
    End

    It 'gives javascript-typescript for a TypeScript-only change'
      change web/kit/index.ts
      When run affected --codeql
      The output should eq '["javascript-typescript"]'
    End

    It 'gives both for a mixed change'
      change lib-a/a.go web/kit/index.ts
      When run affected --codeql
      The output should eq '["go","javascript-typescript"]'
    End

    It 'gives [] for a Markdown-only change'
      change app/docs/guide.md
      When run affected --codeql
      The output should eq '[]'
    End

    It 'gives both when everything runs'
      change go.work
      When run affected --codeql
      The output should eq '["go","javascript-typescript"]'
      The stderr should include 'shared'
    End

    It 'is not a pull request run when asked on a push'
      change app/docs/guide.md
      When run with_event push --codeql
      The output should eq '["go","javascript-typescript"]'
      The stderr should include 'push'
    End
  End

  Describe 'running everything when in doubt'
    Describe
      Parameters
        push
        workflow_dispatch
        schedule
      End
      It "runs everything for a $1 event"
        change README.md
        When run with_event "$1" --json lib-a solo
        The output should eq '["lib-a","solo"]'
        The stderr should include "a $1 run, not a pull request's: everything"
      End
    End

    It 'does not for a pull_request event'
      change README.md
      When run with_event pull_request --json lib-a solo
      The output should eq '[]'
    End

    Describe 'a push with --before, as main runs each merge'
      It 'selects what the push changed and everything that depends on it'
        change lib-a/a.go
        When run env GITHUB_EVENT_NAME=push "${AFFECTED_SH}" "--before=${BASE}" --json lib-a lib-b app solo
        The status should be success
        The output should eq '["lib-a","lib-b","app"]'
      End

      It 'still runs everything for a shared path'
        change go.work
        When run env GITHUB_EVENT_NAME=push "${AFFECTED_SH}" "--before=${BASE}" --json lib-a solo
        The output should eq '["lib-a","solo"]'
        The stderr should include 'go.work is shared: everything'
      End

      It 'runs everything for a before it does not have'
        change lib-a/a.go
        When run env GITHUB_EVENT_NAME=push "${AFFECTED_SH}" --before=0000000000000000000000000000000000000000 --json lib-a solo
        The output should eq '["lib-a","solo"]'
        The stderr should include 'no base to compare with: everything'
      End

      It 'leaves other events running everything'
        change lib-a/a.go
        When run env GITHUB_EVENT_NAME=schedule "${AFFECTED_SH}" "--before=${BASE}" --json lib-a solo
        The output should eq '["lib-a","solo"]'
        The stderr should include 'a schedule run, not a pull request'"'"'s: everything'
      End
    End

    It 'runs everything for an unknown base'
      change lib-a/a.go
      When run affected --base=0000000000000000000000000000000000000000 --json lib-a solo
      The output should eq '["lib-a","solo"]'
      The stderr should include 'no base to compare with: everything'
    End

    It 'runs everything with no base and no main to find a merge-base with'
      change README.md
      When run "${AFFECTED_SH}" --json lib-a solo
      The output should eq '["lib-a","solo"]'
      The stderr should include 'no base to compare with: everything'
    End

    It 'uses the merge-base with main when there is a main'
      git -C "${REPO}" branch main "${BASE}"
      change lib-a/a.go
      When run "${AFFECTED_SH}" --json lib-a solo
      The output should eq '["lib-a"]'
    End

    It 'runs everything for an empty diff'
      When run affected --base=HEAD --json lib-a solo
      The output should eq '["lib-a","solo"]'
      The stderr should include 'no changed files: everything'
    End

    It 'runs everything when a go.work module has no go.mod'
      remove lib-a/go.mod
      When run affected --json lib-a solo
      The output should eq '["lib-a","solo"]'
      The stderr should include 'everything'
    End

    It 'runs everything when a package.json is malformed'
      write_file web/ui/package.json '{not json'
      git_in "${REPO}" add -A
      git_in "${REPO}" commit -q -m broken
      When run affected --json lib-a solo
      The output should eq '["lib-a","solo"]'
      The stderr should include 'failed'
    End

    # Nothing to fall back on: CI always names its projects.
    It 'fails, rather than printing nothing, when it cannot list the projects itself'
      write_file web/ui/package.json '{not json'
      git_in "${REPO}" add -A
      git_in "${REPO}" commit -q -m broken
      When run affected
      The status should be failure
      The output should eq ''
      The stderr should include 'parse error'
    End
  End

  Describe '--merge'
    # merge_pr: a branch changing lib-a, merged --no-ff onto a trunk that
    # moved on (solo) since the branch point, as GitHub's merge ref is.
    merge_pr() {
      git_in "${REPO}" switch -q -c feature
      change lib-a/a.go
      git_in "${REPO}" switch -q trunk
      change solo/main.txt
      git_in "${REPO}" merge -q --no-ff -m merge feature
    }

    It 'compares a merge commit with its first parent'
      merge_pr
      When run "${AFFECTED_SH}" --merge --json lib-a lib-b app solo
      The output should eq '["lib-a","lib-b","app"]'
    End

    It 'ignores what landed on the base after the branch point'
      merge_pr
      When run "${AFFECTED_SH}" --merge --json solo
      The output should eq '[]'
    End

    It 'works with --codeql'
      merge_pr
      When run "${AFFECTED_SH}" --merge --codeql
      The output should eq '["go"]'
    End

    It 'runs everything when HEAD is not a merge'
      change lib-a/a.go
      When run "${AFFECTED_SH}" --merge --json lib-a solo
      The output should eq '["lib-a","solo"]'
      The stderr should include 'is not a merge: everything'
    End
  End

  Describe '--macos'
    # A lockfile with bats and another package, at given versions.
    lock() { printf '{"packages":{"node_modules/bats":{"version":"%s"},"node_modules/left-pad":{"version":"%s"}}}' "$1" "$2"; }
    commit_file() { # commit_file FILE CONTENT
      write_file "$1" "$2"
      git_in "${REPO}" add -A
      git_in "${REPO}" commit -q -m "$1"
    }
    # ci LIB_CMD SOLO_CMD [TOP] [SOLO_COMMENT]: a workflow with a macOS job each.
    ci() {
      printf 'name: %s\non: push\njobs:\n  # The library.\n  mac-lib:\n    steps:\n      - run: %s\n\n  # %s\n  mac-solo:\n    steps:\n      - run: %s\n' "${3:-ci}" "$1" "${4:-Solo.}" "$2"
    }
    macos_setup() {
      commit_file .github/workflows/macos.yml "$(ci one two)"
      commit_file package-lock.json "$(lock 1 1)"
      BASE="$(git -C "${REPO}" rev-parse HEAD)"
    }
    BeforeEach 'macos_setup'
    Describe 'shared for Linux, not for macOS'
      Parameters
        .github/workflows/other.yml
        .github/workflows/ci.yml
        .github/dependabot.yml
        dev-tools/anything/deep/file.txt
        dev-tools/ci/affected.sh
        stylelint.config.mjs
        .gitignore
      End
      It "selects nothing for $1"
        change "$1"
        When run affected --macos lib-a@mac-lib solo@mac-solo
        The status should be success
        The output should eq ''
      End
    End

    Describe 'shared for macOS too'
      Parameters
        .github/actions/setup/action.yml
        go.work
        go.work.sum
      End
      It "runs everything for $1"
        change "$1"
        When run affected --macos lib-a@mac-lib solo@mac-solo
        The output should eq 'lib-a
solo'
        The stderr should include "$1 is shared: everything"
      End
    End

    It 'still selects a project and its dependants'
      change lib-a/a.go
      When run affected --macos --json lib-a@mac-lib app@mac-app solo@mac-solo
      The output should eq '["lib-a","app"]'
    End

    Describe 'what go.sh reads'
      Parameters
        dev-tools/lint/go.sh
        dev-tools/lint/lib.sh
        dev-tools/lint/go.sum
        dev-tools/require_bash.sh
      End
      It "selects only the projects whose test.sh runs it for $1"
        change "$1"
        When run affected --macos lib-a@mac-lib solo@mac-solo
        The output should eq 'lib-a'
      End
    End

    It "selects a job when its own definition changes, and no other"
      commit_file .github/workflows/macos.yml "$(ci one changed)"
      When run affected --macos lib-a@mac-lib solo@mac-solo
      The status should be success
      The output should eq 'solo'
    End

    It "does not count another project's job as a dependency"
      commit_file .github/workflows/macos.yml "$(ci changed two)"
      When run affected --macos lib-a@mac-lib lib-b@mac-solo
      The output should eq 'lib-a'
    End

    It 'does not count comments in macos.yml'
      commit_file .github/workflows/macos.yml "$(ci one two ci Reworded.)"
      When run affected --macos lib-a@mac-lib solo@mac-solo
      The status should be success
      The output should eq ''
    End

    It "runs everything when macos.yml's settings outside the jobs change"
      commit_file .github/workflows/macos.yml "$(ci one two renamed)"
      When run affected --macos lib-a@mac-lib solo@mac-solo
      The output should eq 'lib-a
solo'
      The stderr should include 'settings outside its jobs changed: everything'
    End

    It 'runs everything when macos.yml has no such job'
      commit_file .github/workflows/macos.yml "$(ci one changed)"
      When run affected --macos lib-a@mac-lib solo@no-such-job
      The output should eq 'lib-a
solo'
      The stderr should include 'has no job no-such-job'
    End

    It 'selects a bats suite when the locked bats changes'
      commit_file package-lock.json "$(lock 2 1)"
      When run affected --macos solo@mac-solo slop-review@mac-lib
      The output should eq 'slop-review'
    End

    It 'does not run what installs no packages for a package.json change'
      commit_file package.json '{"name":"renamed","workspaces":["web/ui","web/kit"]}'
      When run affected --macos lib-a@mac-lib slop-bot@mac-solo
      The output should eq 'slop-bot'
    End

    It 'does not for any other locked package'
      commit_file package-lock.json "$(lock 1 2)"
      When run affected --macos slop-review@mac-lib solo@mac-solo
      The status should be success
      The output should eq ''
    End

    It 'selects a job that installs every package for any of them'
      commit_file package-lock.json "$(lock 1 2)"
      When run affected --macos slop-review@mac-lib slop-bot@mac-solo
      The output should eq 'slop-bot'
    End

    It 'runs everything when the lockfile cannot be read'
      commit_file package-lock.json '{not json'
      When run affected --macos lib-a@mac-lib solo@mac-solo
      The output should eq 'lib-a
solo'
      The stderr should include 'failed'
    End

    Describe
      Parameters
        push
        workflow_dispatch
      End
      It "runs everything for a $1 event"
        change README.md
        When run with_event "$1" --macos --json lib-a@mac-lib solo@mac-solo
        The output should eq '["lib-a","solo"]'
        The stderr should include 'everything'
      End
    End

    It 'runs everything for an unknown base'
      When run affected --base=0000000000000000000000000000000000000000 --macos solo@mac-solo
      The output should eq 'solo'
      The stderr should include 'no base to compare with: everything'
    End
  End

  Describe 'usage'
    It 'exits 2 for --macos with no project'
      When run affected --macos
      The status should eq 2
      The stderr should include 'usage:'
    End

    It 'exits 2 for --macos with a project that names no job'
      When run affected --macos lib-a@mac-lib solo
      The status should eq 2
      The stderr should include 'usage:'
    End

    It 'exits 2 for a job without --macos'
      When run affected lib-a@mac-lib
      The status should eq 2
      The stderr should include 'usage:'
    End

    It 'exits 2 for an unknown flag'
      When run affected --bogus
      The status should eq 2
      The stderr should include 'usage:'
    End

    Describe
      Parameters
        'a b'
        'a"b'
        'a;b'
      End
      It "exits 2 for the project name $1"
        When run affected "$1"
        The status should eq 2
        The stderr should include 'usage:'
      End
    End

    It 'exits 2 for an empty --base'
      When run affected --base=
      The status should eq 2
      The stderr should include 'usage:'
    End

    It "exits 2 for --base=MERGE, which is --merge's marker"
      When run affected --base=MERGE
      The status should eq 2
      The stderr should include 'usage:'
    End

    It 'exits 2 when --codeql is given projects'
      When run affected --codeql lib-a
      The status should eq 2
      The stderr should include 'usage:'
    End
  End
End

# The real repo's dependency graph, in a local clone so a change can be
# committed to it.
Describe 'the real repo'
  clone_setup() {
    CLONE_DIR="$(mktemp -d)"
    # CI's checkout is shallow, and git warns about that on stderr, which
    # shellspec counts as a hook's error: show it only on a failure.
    local out
    out="$(git clone -q "${AFFECTED_REAL_ROOT}" "${CLONE_DIR}/repo" 2>&1)" || {
      echo "${out}" >&2
      return 1
    }
  }
  clone_cleanup() {
    rm -rf "${CLONE_DIR}"
  }
  BeforeAll 'clone_setup'
  AfterAll 'clone_cleanup'

  # real_affected FILE PROJECT...: the projects a change to FILE affects.
  real_affected() {
    local file="$1"
    shift
    mkdir -p "$(dirname "${CLONE_DIR}/repo/${file}")"
    echo change >> "${CLONE_DIR}/repo/${file}"
    git_in "${CLONE_DIR}/repo" add -A
    git_in "${CLONE_DIR}/repo" commit -q -m change
    AFFECTED_ROOT="${CLONE_DIR}/repo" "${AFFECTED_SH}" --base=HEAD~1 "$@"
  }

  It 'selects ticketing and slop-bot and skips the unrelated review service'
    When run real_affected ticketing/spec_probe.txt slop-bot slop-review ticketing
    The status should be success
    The output should include 'slop-bot'
    The output should include 'ticketing'
    The output should not include 'slop-review'
  End

  # main's run of a merge (ci.yml's changes job on a push): a change to the
  # ticket library still tests every project built on it.
  It 'selects ticketing and each of its consumers on a push to main'
    push_affected() {
      local file="$1"
      shift
      echo change >> "${CLONE_DIR}/repo/${file}"
      git_in "${CLONE_DIR}/repo" add -A
      git_in "${CLONE_DIR}/repo" commit -q -m change
      GITHUB_EVENT_NAME=push AFFECTED_ROOT="${CLONE_DIR}/repo" "${AFFECTED_SH}" --before=HEAD~1 "$@"
    }
    When run push_affected ticketing/spec_probe.txt dev-tools/gate harness js-components slop-bot slop-review slop-tickets slop-voice ticketing
    The status should be success
    The output should eq 'harness
slop-bot
slop-tickets
slop-voice
ticketing'
  End

  # Every consumer of the shared harness module runs for a change to it.
  It 'selects harness and slop-bot for a change to harness'
    When run real_affected harness/spec_probe.txt harness slop-bot slop-review slop-tickets ticketing
    The status should be success
    The output should eq 'harness
slop-bot'
  End

  # The voice service shares no module with the others.
  It 'selects slop-voice alone for a change to it'
    When run real_affected slop-voice/spec_probe.txt harness slop-bot slop-review slop-tickets slop-voice ticketing
    The status should be success
    The output should eq 'slop-voice'
  End

  Describe 'shared kit fixtures'
    Parameters
      testdata/go-server-kit/auth/login/testdata/local_redirect_cases.json
      testdata/go-server-kit/privacy/inventory/testdata/cookie_table.golden.md
    End

    It "selects js-components for $1"
      When run real_affected "$1" js-components slop-bot
      The status should be success
      The output should eq 'js-components'
    End
  End

  Describe 'the frontend and its shared UI'
    Parameters
      js-components/ui/spec_probe.txt
      slop-bot/web-console/src/spec_probe.ts
    End

    It "selects the workspace test image and the consuming service for $1"
      When run real_affected "$1" js-components slop-bot slop-review
      The status should be success
      The output should eq 'js-components
slop-bot'
    End
  End

  # The macOS jobs, for changes to what ran them all before --macos: what
  # each job runs or reads, checked against the real scripts.
  Describe 'macOS jobs'
    macos_names() {
      sed -nE 's/^[[:space:]]*MACOS_(PROJECTS|GO_LIBRARIES):[[:space:]]*//p' "${AFFECTED_REAL_ROOT}/.github/workflows/macos.yml" | tr ' ' '\n'
    }
    real_macos() { # real_macos FILE: the projects whose macOS jobs run, on one line
      local -a names
      mapfile -t names < <(macos_names)
      real_affected "$1" --macos "${names[@]}" | paste -sd ' ' -
    }
    Parameters
      dev-tools/gate/spec_probe.go 'dev-tools'
      dev-tools/lint/revive.toml 'dev-tools dev-tools/quality slop-bot slop-review slop-review/report harness ticketing'
      dev-tools/quality/internal/testsupport/spec_probe.go 'dev-tools dev-tools/quality slop-review'
      bats/lib/repo_test/spec_probe.bash 'dev-tools slop-review'
      stylelint.config.mjs 'dev-tools'
      slop-review/spec_probe.go 'slop-review'
      slop-review/report/spec_probe.go 'slop-review slop-review/report'
      harness/spec_probe.go 'slop-bot harness'
      ticketing/spec_probe.go 'slop-bot harness ticketing'
      .github/workflows/codeql.yml ''
    End
    It "runs $1's and no others"
      When run real_macos "$1"
      The status should be success
      The output should eq "$2"
    End
  End

  # A job gated on a name the changes job never asks about would never run:
  # the changes job passes PROJECTS: <names> (and the library lists) to
  # affected.sh, and jobs gate on
  # contains(fromJSON(needs.changes.outputs.projects), '<name>').
  # macos.yml's MACOS_ lists and gates work the same way.
  Describe 'ci.yml and macos.yml'
    CI_YML="${CI_YML:-${AFFECTED_REAL_ROOT}/.github/workflows/ci.yml}"
    MACOS_YML="${MACOS_YML:-${AFFECTED_REAL_ROOT}/.github/workflows/macos.yml}"

    gated_names() {
      grep -oE "contains\(fromJSON\(needs\.changes\.outputs\.projects\), '[^']+'\)" "${CI_YML}" |
      sed -E "s/.*, '([^']+)'\)/\1/" | sort -u
    }
    listed_names() { # listed_names VAR: the names the changes job's VAR lists
      sed -nE "s/^[[:space:]]*$1:[[:space:]]*(.*[^[:space:]])[[:space:]]*\$/\\1/p" "${CI_YML}" "${MACOS_YML}" | tr ' ' '\n'
    }
    bad_names() { # gated names that are no directory or are not in PROJECTS
      local name
      local -a listed
      mapfile -t listed < <(listed_names PROJECTS)
      [[ -n "$(gated_names)" ]] || echo "no job gated on projects"
      while read -r name; do
        [[ -d "${AFFECTED_REAL_ROOT}/${name}" ]] || echo "${name}: not a directory"
        [[ " ${listed[*]} " == *" ${name} "* ]] || echo "${name}: not in PROJECTS"
      done < <(gated_names)
    }
    bad_libraries() { # library names that are no Go module, or on macOS only
      local name
      local -a libs
      mapfile -t libs < <(listed_names GO_LIBRARIES)
      ((${#libs[@]})) || echo "no GO_LIBRARIES"
      while read -r name; do
        [[ -f "${AFFECTED_REAL_ROOT}/${name}/go.mod" ]] || echo "${name}: not a Go module"
      done < <(listed_names GO_LIBRARIES)
      while read -r name; do
        [[ " ${libs[*]} " == *" ${name} "* ]] || echo "${name}: on macOS but not in GO_LIBRARIES"
      done < <(listed_names MACOS_GO_LIBRARIES | sed 's/@.*//')
    }
    # Each macOS job as "<project>@<job>", by the gate it has: what
    # MACOS_PROJECTS must list. "?" for one gated on anything else.
    macos_gates() {
      awk '
        function done() {
          if (macos && !libs) print (project == "" ? "?" : project) "@" job
          macos = libs = 0; project = ""
        }
        /^  [a-z][a-z-]*:$/ { done(); job = $1; sub(/:$/, "", job) }
        /^    runs-on: macos/ { macos = 1 }
        /^    if: contains\(fromJSON\(needs\.changes\.outputs\.macos_projects\), / { project = $0; gsub(/^[^\047]*\047|\047.*$/, "", project) }
        /^    if: needs\.changes\.outputs\.macos_go_libraries != / { libs = 1 }
        END { done() }
      ' "${MACOS_YML}" | sort
    }
    macos_mismatch() { # what is in only one of the gates and the list
      [[ -n "$(macos_gates)" ]] || echo "no macOS job"
      comm -3 <(macos_gates) <(listed_names MACOS_PROJECTS | sort)
      listed_names MACOS_GO_LIBRARIES | grep -v '@macos-go-libraries$'
      grep -q '^  macos-go-libraries:$' "${MACOS_YML}" || echo "no job macos-go-libraries"
    }

    It 'gates jobs only on projects that exist and that the changes job asks for'
      When call bad_names
      The output should eq ''
    End

    It 'gates each macOS job on the project the changes job names it for'
      When call macos_mismatch
      The output should eq ''
    End

    # ci-ok waits for every job in ci.yml, and a macOS one can wait hours.
    It 'keeps macOS jobs out of ci.yml, which merges wait for'
      When run grep -n 'runs-on: macos' "${CI_YML}"
      The status should eq 1
      The output should eq ''
    End

    It 'lists only Go modules as libraries, the macOS ones among them'
      When call bad_libraries
      The output should eq ''
    End

    # The other way: a new module or suite must get a job, or be excluded
    # here with the reason, so none goes without CI unnoticed. A directory
    # counts as covered only by its own name: one inside a gated project is
    # not run by that project's job just for being there.
    # GO_WORK and REPO are overridable for the negative runs.
    NOT_IN_CI=(
      # Run by the dev-tools job, which is gated on dev-tools.
      dev-tools/ci
      # Run by the slop-review job, whose project depends on it.
      slop-review/report
      # Both modes run from js-components/native_test.sh in the js-components job.
      slop-bot/web-console
    )
    covered_names() { # what some job is gated on, or a library list names
      gated_names
      listed_names GO_LIBRARIES
      printf '%s\n' "${NOT_IN_CI[@]}"
    }
    uncovered() { # uncovered DIR...: those neither run by CI nor excluded
      comm -23 <(printf '%s\n' "$@" | sort -u) <(covered_names | sort -u)
    }
    go_work_modules() {
      sed -nE 's#^[[:space:]]*(use[[:space:]]+)?\./([^[:space:]]+)[[:space:]]*$#\2#p' "${GO_WORK:-${AFFECTED_REAL_ROOT}/go.work}"
    }
    test_sh_dirs() {
      git -C "${REPO:-${AFFECTED_REAL_ROOT}}" ls-files ':(glob)**/test.sh' | sed -n 's#/test\.sh$##p'
    }
    uncovered_modules() {
      local -a mods
      mapfile -t mods < <(go_work_modules)
      ((${#mods[@]})) || echo "go.work names no modules"
      uncovered "${mods[@]}"
    }
    uncovered_suites() {
      local -a dirs
      mapfile -t dirs < <(test_sh_dirs)
      ((${#dirs[@]})) || echo "no test.sh found"
      uncovered "${dirs[@]}"
    }

    It 'runs every go.work module, or excludes it with a reason'
      When call uncovered_modules
      The output should eq ''
    End

    It 'runs every test.sh, or excludes its directory with a reason'
      When call uncovered_suites
      The output should eq ''
    End

    # A quality.sh nothing here runs lets a pull request merge a regression
    # that the weekly prune then fails on. Only an unconditional `- run:` step
    # counts: one behind an `if:` may skip the project.
    quality_runs() { # the directories whose quality.sh a step runs
      local dir
      sed -nE 's#^[[:space:]]*- run: (.+)/quality\.sh$#\1#p' "${CI_YML}" | while IFS= read -r dir; do
        # shellcheck disable=SC2016 # GitHub's expression, not the shell's
        if [[ "${dir}" == '${{ matrix.lib }}' ]]; then
          listed_names GO_LIBRARIES
        else
          echo "${dir}"
        fi
      done
    }
    unrun_quality() {
      local dirs
      dirs="$(git -C "${REPO:-${AFFECTED_REAL_ROOT}}" ls-files ':(glob)**/quality.sh' | sed 's#/quality\.sh$##')"
      [[ -n "${dirs}" ]] || echo "no quality.sh found"
      comm -23 <(sort -u <<< "${dirs}") <(quality_runs | sort -u)
    }

    It 'runs every quality.sh'
      When call unrun_quality
      The output should eq ''
    End
  End
End
