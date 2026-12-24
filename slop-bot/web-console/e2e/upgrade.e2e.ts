import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, renameSync, symlinkSync } from "node:fs";
import { join, resolve } from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { chromium, type Page } from "playwright";
import { eventually, fixture, stepTimeout } from "./fixture.ts";

// The parent of the browser listener change has the Go-only sparse builder.
const beforeWeb = "0229ee4e9c90b770f510bfae9d936e7ecdb846ae";
const root = resolve(import.meta.dirname, "../../..");

await test("first and subsequent source upgrades include the shell without Node", async t => {
  const box = fixture();
  t.after(box.clean);
  box.build();
  const archived = join(box.home, "old.tar");
  const old = join(box.home, "old");
  mkdirSync(old);
  execFileSync("git", ["archive", "--output", archived, beforeWeb], { cwd: root });
  execFileSync("tar", ["-xf", archived, "-C", old]);
  execFileSync(box.go, ["build", "-trimpath", "-o", box.binary, "./cmd/slop-bot"], { cwd: join(old, "slop-bot") });
  const tools = join(box.home, "tools");
  mkdirSync(tools);
  symlinkSync(box.go, join(tools, "go"));
  const caches = JSON.parse(execFileSync(box.go, ["env", "-json", "GOMODCACHE", "GOCACHE"], { encoding: "utf8" }));
  const ref = execFileSync("git", ["rev-parse", "HEAD"], { encoding: "utf8" }).trim();
  const upgrade = () => execFileSync(box.binary, [
    "upgrade-build", "--repo", pathToFileURL(root).href, "--ref", ref, "--no-restart", "--binary", box.binary,
  ], { cwd: box.home, env: { ...box.env, ...caches, PATH: tools + ":" + box.env.PATH } });
  const browser = await chromium.launch();
  t.after(() => browser.close());
  async function checkBuild() {
    upgrade();
    assert.ok(existsSync(box.binary + ".prev"));
    const daemon = await box.start();
    try {
      const page = await browser.newPage();
      await page.goto(daemon.origin + "/manage/");
      await page.getByText("Connected", { exact: true }).waitFor({ timeout: stepTimeout });
      await page.close();
    } finally {
      await daemon.stop();
    }
  }
  await checkBuild();
  await checkBuild();
});

// The last build that served the console at /, as phones installed it.
const consoleAtRoot = "71656ea4232c28ac52ee83eea82922464b142594";

// A browser tells installed apps apart by the manifest's id, which
// defaults to its start_url.
async function identity(page: Page) {
  const href = new URL(await page.locator("link[rel=manifest]").getAttribute("href") ?? "", page.url()).href;
  const manifest: { id?: string; start_url: string } = await (await page.request.get(href)).json();
  return new URL(manifest.id ?? manifest.start_url, href).href;
}

function workerCaches(page: Page) {
  return page.evaluate(async () => (await caches.keys()).filter(name => name.startsWith("slop-bot-static-")));
}

await test("an app installed from / keeps working after the console moves", async t => {
  const box = fixture();
  t.after(box.clean);
  box.build();
  const current = box.binary + ".new";
  renameSync(box.binary, current);
  const archived = join(box.home, "root.tar");
  const old = join(box.home, "root");
  mkdirSync(old);
  execFileSync("git", ["archive", "--output", archived, consoleAtRoot], { cwd: root });
  execFileSync("tar", ["-xf", archived, "-C", old]);
  execFileSync(box.go, ["build", "-trimpath", "-o", box.binary, "./cmd/slop-bot"], { cwd: join(old, "slop-bot") });

  const browser = await chromium.launch();
  t.after(() => browser.close());
  const context = await browser.newContext();

  const before = await box.start();
  t.after(before.stop);
  let page = await context.newPage();
  page.setDefaultTimeout(stepTimeout);
  await page.goto(before.origin);
  await page.getByText("Connected", { exact: true }).waitFor();
  await page.evaluate(async () => { await navigator.serviceWorker.ready; });
  const installed = await identity(page);
  const [oldCache] = await workerCaches(page);
  assert.ok(installed, "app id");
  assert.ok(oldCache, "worker cache");
  await page.close();
  await before.stop();

  renameSync(current, box.binary);
  const after = await box.start(false, new URL(before.origin).port);
  t.after(after.stop);
  // The installed app opens its start URL, /, which now offers the console
  // beside the kanban.
  page = await context.newPage();
  page.setDefaultTimeout(stepTimeout);
  await page.goto(after.origin);
  await page.getByRole("link", { name: /Console/ }).click();
  await page.getByText("Connected", { exact: true }).waitFor();
  assert.equal(new URL(page.url()).pathname, "/manage/");
  assert.equal(await identity(page), installed);
  // The new worker installs beside the old one, takes over once the old
  // one's last tab has gone, and drops the old assets.
  await eventually(() => page.evaluate(async () =>
    (await navigator.serviceWorker.getRegistration("/"))?.waiting?.state), "installed");
  await page.close();
  page = await context.newPage();
  page.setDefaultTimeout(stepTimeout);
  await page.goto(after.origin + "/?view=settings");
  await page.getByRole("heading", { name: "Settings" }).waitFor();
  await eventually(async () => {
    const names = await workerCaches(page);
    return names.length === 1 && names[0] !== oldCache;
  }, true);
  const worker = await page.evaluate(async () => {
    const registration = await navigator.serviceWorker.ready;
    return { scope: registration.scope, script: registration.active?.scriptURL };
  });
  assert.deepEqual(worker, { scope: after.origin + "/", script: after.origin + "/worker.js" });
});
