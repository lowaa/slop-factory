#!/usr/bin/env node
// Fails the lint when anything outside the parked js-components packages
// (js-components/parked.txt) depends on one. A parked package's tests don't
// run, so its first user must turn them back on in the same change; this is
// what stops that being forgotten. Parked packages may depend on each other.
//
//   node dev-tools/lint/parked.mjs
//
// Prints a finding a line, for ratchet.sh, and the details on stderr:
//
//   <dir>/package.json depends-on-parked <package name>
//                     an npm workspace that lists a parked package in any of
//                     its dependency sections
//   <file> imports-parked <package dir>
//                     tracked or untracked source (JS, TS, SCSS, CSS) that
//                     imports, requires or @uses a parked package by name, or
//                     by a relative path into its directory
//   js-components/parked.txt not-a-package <dir>
//                     a line naming no package, which would park nothing
//
// LINT_REPO: the specs check a scratch repo.
import { execFileSync } from "node:child_process";
import { existsSync, readdirSync, readFileSync } from "node:fs";
import { join, posix, resolve } from "node:path";

const LIST = "js-components/parked.txt";
const SOURCE = /\.(?:[cm]?[jt]sx?|scss|css)$/;
// Each pattern captures a module specifier. Statements are not parsed: a
// specifier in a comment or string that reads like an import counts too,
// which errs on the side of a finding.
const SPECIFIERS = [
  // import x from "m", import { a, b } from "m", export * from "m"; [^;] keeps
  // the match to one statement while spanning a multi-line import list.
  /\b(?:import|export)\s[^;'"`]*?\bfrom\s*["']([^"']+)["']/g,
  /\bimport\s*["']([^"']+)["']/g,
  /\b(?:import|require)\s*\(\s*["']([^"']+)["']/g,
  /@(?:use|forward|import)\s+["']~?([^"']+)["']/g,
];

const repo = resolve(process.env.LINT_REPO ?? join(import.meta.dirname, "../.."));
const readJson = (rel) => JSON.parse(readFileSync(join(repo, rel), "utf8"));

const findings = [];
function find(line, detail) {
  findings.push(line);
  console.error(`  ${line}: ${detail}`);
}

const parked = new Map(); // dir -> package name
for (const raw of readFileSync(join(repo, LIST), "utf8").split("\n")) {
  const dir = raw.replace(/#.*/, "").trim();
  if (!dir) continue;
  if (!existsSync(join(repo, dir, "package.json"))) {
    find(`${LIST} not-a-package ${dir}`, `${dir} has no package.json`);
    continue;
  }
  parked.set(dir, readJson(join(dir, "package.json")).name);
}
const parkedNames = new Map([...parked].map(([dir, name]) => [name, dir]));
const inParked = (path) => [...parked.keys()].find((dir) => path === dir || path.startsWith(`${dir}/`));

function workspaces() {
  const declared = readJson("package.json").workspaces ?? [];
  const patterns = Array.isArray(declared) ? declared : (declared.packages ?? []);
  return patterns.flatMap((pattern) => {
    const clean = pattern.replace(/\/$/, "");
    if (!clean.endsWith("/*")) return [clean];
    const parent = clean.slice(0, -2);
    return readdirSync(join(repo, parent), { withFileTypes: true })
      .filter((entry) => entry.isDirectory())
      .map((entry) => `${parent}/${entry.name}`);
  });
}

for (const dir of workspaces()) {
  if (inParked(dir) || !existsSync(join(repo, dir, "package.json"))) continue;
  const pkg = readJson(join(dir, "package.json"));
  for (const section of ["dependencies", "devDependencies", "peerDependencies", "optionalDependencies"]) {
    for (const name of Object.keys(pkg[section] ?? {})) {
      if (parkedNames.has(name)) {
        find(`${dir}/package.json depends-on-parked ${name}`, `${section} names ${name}, parked in ${LIST}`);
      }
    }
  }
}

// The parked directory a specifier reaches, if any.
function target(file, specifier) {
  if (specifier.startsWith(".")) return inParked(posix.normalize(posix.join(posix.dirname(file), specifier)));
  for (const [name, dir] of parkedNames) {
    if (specifier === name || specifier.startsWith(`${name}/`)) return dir;
  }
  return undefined;
}

const files = execFileSync("git", ["-C", repo, "ls-files", "-z", "--cached", "--others", "--exclude-standard"], {
  encoding: "utf8",
  maxBuffer: 64 * 1024 * 1024,
})
  .split("\0")
  .filter((file) => SOURCE.test(file) && !inParked(file) && !file.split("/").includes("node_modules"));
for (const file of files) {
  // ls-files lists a deleted but unstaged file too.
  if (!existsSync(join(repo, file))) continue;
  const text = readFileSync(join(repo, file), "utf8");
  const reached = new Set();
  for (const pattern of SPECIFIERS) {
    for (const [, specifier] of text.matchAll(pattern)) {
      const dir = target(file, specifier);
      if (dir && !reached.has(dir)) {
        reached.add(dir);
        find(`${file} imports-parked ${dir}`, `imports "${specifier}", parked in ${LIST}`);
      }
    }
  }
}

if (findings.length) {
  console.error(`parked: turn a package's tests on (${LIST} says how) in the change that starts using it`);
}
for (const line of findings.sort()) console.log(line);
