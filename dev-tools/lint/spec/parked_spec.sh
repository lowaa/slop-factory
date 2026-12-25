# shellcheck shell=bash

Describe 'parked.mjs'
  BeforeEach parked_setup
  AfterEach scratch_cleanup

  It 'finds nothing while only parked packages use each other, and comments only name them'
    When run node "${PARKED_MJS}"
    The status should be success
    The output should eq ''
    The error should eq ''
  End

  Describe 'a dependency section'
  Parameters
    dependencies
    devDependencies
    peerDependencies
    optionalDependencies
  End
  It "finds a workspace whose $1 name a parked package"
    write_file app/package.json "{\"name\": \"@r/app\", \"$1\": {\"@r/base\": \"*\", \"@r/auth\": \"*\"}}"
    When run node "${PARKED_MJS}"
    The status should be success
    The output should eq 'app/package.json depends-on-parked @r/auth'
    The error should include "$1 names @r/auth"
    The error should include 'js-components/parked.txt says how'
  End
  End

  It 'finds an import of a parked package by name, a subpath and a multi-line import alike'
    write_file app/src/main.ts 'import {
  auth,
} from "@r/auth";
export { consent } from "@r/privacy/src/index";
export const main = auth;'
    When run node "${PARKED_MJS}"
    The output should eq 'app/src/main.ts imports-parked js-components/auth
app/src/main.ts imports-parked js-components/privacy'
    The error should include 'imports "@r/auth"'
  End

  Describe 'a source file'
  Parameters
    "app/src/lazy.ts" 'export const lazy = () => import("@r/auth");'
    "app/src/bare.ts" 'import "@r/auth";'
    "app/src/old.cjs" 'module.exports = require("@r/auth");'
    "app/src/style.scss" '@use "@r/auth/src/auth";'
    "js-components/base/src/near.ts" 'import { auth } from "../../auth/src/auth";'
  End
  It "finds a dependency in $1"
    write_file "$1" "$2"
    When run node "${PARKED_MJS}"
    The output should eq "$1 imports-parked js-components/auth"
    The error should include 'parked in js-components/parked.txt'
  End
  End

  It 'reads untracked files'
    write_file app/src/new.ts 'import { auth } from "@r/auth";'
    When run node "${PARKED_MJS}"
    The output should eq 'app/src/new.ts imports-parked js-components/auth'
    The error should include 'imports "@r/auth"'
  End

  It 'lets anything use a package once it leaves the list'
    write_file app/src/new.ts 'import { auth } from "@r/auth";'
    write_file js-components/parked.txt 'js-components/privacy'
    write_file js-components/auth/package.json '{"name": "@r/auth", "dependencies": {"@r/base": "*"}}'
    write_file js-components/auth/src/auth.ts 'export const auth = 1;'
    When run node "${PARKED_MJS}"
    The output should eq ''
    The error should eq ''
  End

  It 'finds a line of the list that names no package'
    write_file js-components/parked.txt 'js-components/auth
js-components/gone'
    When run node "${PARKED_MJS}"
    The output should eq 'js-components/parked.txt not-a-package js-components/gone'
    The error should include 'no package.json'
  End

  It 'fails, rather than finding nothing, without the list'
    rm "${REPO}/js-components/parked.txt"
    When run node "${PARKED_MJS}"
    The status should be failure
    The error should include 'parked.txt'
  End
End
