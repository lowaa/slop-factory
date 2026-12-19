import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, symlinkSync } from "node:fs";
import { join, resolve } from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { chromium } from "playwright";
import { fixture } from "./fixture.ts";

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
  execFileSync("go", ["build", "-trimpath", "-o", box.binary, "./cmd/slop-bot"], { cwd: join(old, "slop-bot") });
  const tools = join(box.home, "tools");
  mkdirSync(tools);
  symlinkSync(execFileSync("which", ["go"], { encoding: "utf8" }).trim(), join(tools, "go"));
  const caches = JSON.parse(execFileSync("go", ["env", "-json", "GOMODCACHE", "GOCACHE"], { encoding: "utf8" }));
  const ref = execFileSync("git", ["rev-parse", "HEAD"], { encoding: "utf8" }).trim();
  const upgrade = () => execFileSync(box.binary, [
    "upgrade-build", "--repo", pathToFileURL(root).href, "--ref", ref, "--no-restart", "--binary", box.binary,
  ], { cwd: box.home, env: { ...box.env, ...caches, PATH: tools + ":" + box.env.PATH } });
  upgrade();
  assert.ok(existsSync(box.binary + ".prev"));
  assert.match(box.cli("web", "--help"), /open/);
  upgrade();
  const daemon = await box.start();
  try {
    const browser = await chromium.launch();
    try {
      const page = await browser.newPage();
      await page.goto(daemon.origin);
      await page.getByText("Connected", { exact: true }).waitFor({ timeout: 10000 });
    } finally {
      await browser.close();
    }
  } finally {
    await daemon.stop();
  }
});
