import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import { mkdirSync, mkdtempSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { networkInterfaces, tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { createInterface } from "node:readline";
import { test, type TestContext } from "node:test";
import { setTimeout } from "node:timers/promises";
import { chromium, type Page } from "playwright";

// The private namespace's stand-in for this machine's network address.
export const network = "192.0.2.1";

const app = resolve(import.meta.dirname, "../..");

// Both only stop a hang, and a passing test on a loaded machine stays far
// from them. A step's comes first, as its error names what it waited for.
export const stepTimeout = 60000;
const scenarioTimeout = 600000;

export function executable(name: string) {
  return execFileSync("which", [name], { encoding: "utf8" }).trim();
}

function reposConfig(trial: boolean | undefined) {
  const sample = "{name: sample, path: ~/sample, forge: none}";
  if (trial === undefined) return `repos: [${sample}]`;
  return `repos: [${sample}, {name: trial, path: ~/trial, forge: none, workflow: {enabled: ${trial}}}]`;
}

// trial is a second repo, cloned like sample, with its own team workflow
// default: on or off.
// Outside loopback with an external origin, the daemon listens on every
// address, for a proxy on loopback and for direct clients. open says that
// whoever runs it chose to do that on this machine's own network.
function listening(external: boolean, externalOrigin: string, open: boolean) {
  if (!external) return { address: "127.0.0.1", both: false };
  const both = externalOrigin !== "";
  if (!(both && open) && !networkInterfaces().lo?.some(entry => entry.address === network)) {
    throw new Error("External HTTP test requires the private namespace");
  }
  return { address: both ? "0.0.0.0" : network, both };
}

export function fixture(options: { attachLease?: string; require?: string; uiDir?: string; kanban?: boolean; workflow?: boolean; voice?: Record<string, string>; trial?: boolean } = {}) {
  const go = executable("go");
  const home = mkdtempSync(join(tmpdir(), "sb-"));
  const bin = join(home, "bin");
  const binary = join(bin, "slop-bot");
  const repo = join(home, "sample");
  const env = {
    HOME: home, PATH: bin, GIT_CONFIG_NOSYSTEM: "1", GIT_TERMINAL_PROMPT: "0",
    XDG_CONFIG_HOME: join(home, "config"), XDG_RUNTIME_DIR: join(home, "run"),
    XDG_STATE_HOME: join(home, "state"), XDG_CACHE_HOME: join(home, "cache"),
    XDG_DATA_HOME: join(home, "data"), SLOP_BOT_TEST_FAKE_PI: "1",
  };
  // Optional keys only when set: the upgrade test starts an older build,
  // whose config parser refuses keys it doesn't know.
  function webConfig(listen: string, externalOrigin: string, both: boolean) {
    const fields = ["enabled: true", `listen: "${listen}"`, `external_origin: ${JSON.stringify(externalOrigin)}`];
    if (both) fields.push("allow_direct_access: true");
    if (options.voice) fields.push(`voice: ${JSON.stringify(options.voice)}`);
    if (options.uiDir) fields.push(`ui_dir: ${JSON.stringify(options.uiDir)}`);
    if (options.kanban !== undefined) fields.push(`kanban: ${options.kanban}`);
    return `web: {${fields.join(", ")}}`;
  }
  const workflowConfig = options.workflow === undefined ? "" : `workflow: {enabled: ${options.workflow}}`;
  const run = (command: string, ...args: string[]) =>
    execFileSync(command, args, { env, cwd: home, encoding: "utf8" }).trim();
  const cli = (...args: string[]) => run(binary, ...args);
  function build() {
    mkdirSync(bin);
    mkdirSync(env.XDG_RUNTIME_DIR, { mode: 0o700 });
    symlinkSync(executable("git"), join(bin, "git"));
    execFileSync(go, ["build", "-trimpath", "-o", binary, "./cmd/slop-bot"], { cwd: app });
    // Reuse the adapter's scripted RPC peer. No model, Node or tmux in PATH.
    execFileSync(go, ["test", "-c", "-o", join(bin, "pi"), "../harness/pi"], { cwd: app });
    run("git", "init", "-q", "-b", "main", "seed");
    run("git", "-C", "seed", "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
      "commit", "-qm", "Fixture", "--allow-empty");
    run("git", "clone", "-q", "seed", repo);
    if (options.trial !== undefined) run("git", "clone", "-q", "seed", join(home, "trial"));
  }

  async function start(external = false, port: string | null = "0", externalOrigin = "", open = false) {
    const { address, both } = listening(external, externalOrigin, open);
    const config = join(env.XDG_CONFIG_HOME, "slop-bot");
    mkdirSync(config, { recursive: true });
    writeFileSync(join(config, "slop-bot-config.yaml"), [
      "user: fixture", "default_harness: pi", "harnesses: {pi: {}}",
      `agents: {attach_lease: ${options.attachLease ?? "30s"}}`,
      `doctor: {require: [${options.require ?? ""}]}`,
      workflowConfig,
      "workspace_dir: ~/workspace", reposConfig(options.trial),
      port === null ? "" : webConfig(`${address}:${port}`, externalOrigin, both),
    ].join("\n"));
    const child = spawn(binary, ["daemon"], { env, cwd: home, stdio: ["ignore", "ignore", "pipe"] });
    const closed = once(child, "close");
    const stop = async () => { child.kill(); await closed; };
    const lines = createInterface({ input: child.stderr });
    const ready = new Promise<void>((accept, reject) => {
      let log = "";
      lines.on("line", line => {
        log = (log + line + "\n").slice(-4096);
        if (line.includes("slop-bot daemon running")) accept();
      });
      lines.once("close", () => reject(new Error(log)));
      child.once("error", reject);
    });
    try {
      await ready;
      const health = JSON.parse(cli("health", "--json"));
      const origin = health.web_addr ? "http://" + health.web_addr : "";
      return { origin, stop };
    } catch (error) {
      await stop();
      throw error;
    }
  }
  return { options, build, start, cli, home, binary, env, go, clean: () => rmSync(home, { recursive: true, force: true }) };
}

export type Fixture = ReturnType<typeof fixture>;

// A test of the built daemon. The builds are done before its time starts:
// with a cold cache and a loaded machine they take minutes. They are inside
// the outer test, so that a run filtered by name builds only what it runs.
export function scenario(name: string, body: (t: TestContext, box: Fixture) => Promise<void>, options?: Parameters<typeof fixture>[0]) {
  return test(name, async outer => {
    const box = fixture(options);
    outer.after(box.clean);
    box.build();
    await outer.test("on the built daemon", { timeout: scenarioTimeout }, t => body(t, box));
  });
}

// startWithPage starts box's daemon and opens a browser page on it, both
// closed when t ends.
export async function startWithPage(t: TestContext, box: Fixture) {
  const daemon = await box.start();
  t.after(daemon.stop);
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const page = await browser.newPage();
  page.setDefaultTimeout(stepTimeout);
  return { origin: daemon.origin, page };
}

// Playwright's waitForFunction tests what its predicate returns without
// awaiting it, so an async one passes at once, on its promise. Read an
// asynchronous condition through this instead.
export async function eventually(read: () => Promise<unknown>, expected: unknown) {
  const deadline = performance.now() + stepTimeout;
  let actual = await read();
  while (actual !== expected && performance.now() < deadline) {
    await setTimeout(20); // oxlint-disable-line no-await-in-loop -- each read follows the last
    actual = await read(); // oxlint-disable-line no-await-in-loop -- each read follows the last
  }
  assert.equal(actual, expected);
}

export function workerStatus(page: Page, field: "state" | "note", expected: string) {
  return eventually(() => page.evaluate(async key => {
    const response = await fetch("/api/slopbot.web.v1.WebService/GetDashboard", {
      method: "POST", headers: { "Connect-Protocol-Version": "1", "Content-Type": "application/json" }, body: "{}",
    });
    const dashboard = await response.json();
    return dashboard.agents?.[0]?.[key];
  }, field), expected);
}
