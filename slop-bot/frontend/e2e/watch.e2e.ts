import assert from "node:assert/strict";
import { appendFileSync, mkdirSync, readdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import { chromium, type Page } from "playwright";
import { fixture } from "./fixture.ts";

function line(content: string) {
  return JSON.stringify({ type: "message", message: { role: "assistant", content } }) + "\n";
}

async function seed(page: Page, box: ReturnType<typeof fixture>, origin: string) {
  box.cli("ticket", "create", "--title", "Watch example", "--repo", "sample", "--assign", "--status", "open");
  await page.goto(origin);
  await page.waitForFunction(async () => {
    const result = await fetch("/api/slopbot.web.v1.WebService/GetDashboard", {
      method: "POST", headers: { "Connect-Protocol-Version": "1", "Content-Type": "application/json" }, body: "{}",
    });
    return (await result.json()).agents?.[0]?.state === "stalled";
  });
  const prefix = ".fake-pi-session-";
  const file = readdirSync(join(box.home, "workspace", "t1-sample")).find(name => name.startsWith(prefix));
  assert.ok(file);
  const dir = join(box.home, ".pi", "agent", "sessions", "sample");
  mkdirSync(dir, { recursive: true });
  const path = join(dir, `sample_${file.slice(prefix.length)}.jsonl`);
  writeFileSync(path, Array.from({ length: 100000 }, (_, i) => line(`**Event** ${i + 1}`)).join(""));
  return path;
}

const row = (page: Page, n: number) => page.locator(`[data-position="${n}"]`);

async function measure(page: Page, origin: string, width: number) {
  const session = await page.context().newCDPSession(page);
  const heap = async () => {
    await session.send("HeapProfiler.collectGarbage");
    return (await session.send("Runtime.getHeapUsage")).usedSize;
  };
  await page.goto(origin);
  if (width < 960) await page.getByRole("link", { name: "Open navigation" }).tap();
  await page.getByRole("link", { name: "Watch", exact: true }).press("Enter");
  const link = page.getByRole("link", { name: /#1 · stalled/ });
  await link.waitFor();
  const agent = await link.getAttribute("href");
  assert.ok(agent);
  const baseline = await heap();
  const start = performance.now();
  await link.press("Enter");
  await row(page, 100000).waitFor();
  const initialMs = performance.now() - start;
  assert.equal(await page.getByRole("article").count(), 32);
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), width);
  const older = page.getByRole("button", { name: "Load older" });
  await older.focus();
  const top = () => row(page, 99969).evaluate(node => node.getBoundingClientRect().top);
  const before = await top();
  const paging = performance.now();
  await older.press("Enter");
  await row(page, 99937).waitFor();
  const olderMs = performance.now() - paging;
  assert.ok(Math.abs(await top() - before) <= 1);
  await older.click();
  await row(page, 99905).waitFor();
  await page.getByRole("button", { name: "Load newer" }).click();
  await row(page, 100000).waitFor();
  const nodes = await page.locator(".events *").count();
  const heapDelta = await heap() - baseline;
  assert.ok(nodes < 1500);
  assert.ok(heapDelta < 32 * 1024 * 1024);
  await page.getByRole("button", { name: /Jump to latest/ }).click();
  await page.goBack();
  await link.waitFor();
  assert.equal(await page.locator(".events").count(), 0);
  const afterCloseDelta = await heap() - baseline;
  console.log({ width, initialMs, olderMs, nodes, heapDelta, afterCloseDelta });
  assert.ok(afterCloseDelta < 32 * 1024 * 1024);
  await session.detach();
  return agent;
}

async function reconnect(page: Page, file: string) {
  await page.getByRole("link", { name: /#1 · stalled/ }).click();
  // The harness is still writing a line when the connection drops.
  await page.getByRole("button", { name: "Pause" }).click();
  appendFileSync(file, line("One").slice(0, -2));
  await page.getByText("Follow paused").waitFor();
  await page.context().setOffline(true);
  await page.getByText("Offline · Paused").waitFor();
  appendFileSync(file, line("One").slice(-2) + line("Two"));
  const resume = page.waitForRequest("**/FollowTranscript");
  await page.context().setOffline(false);
  assert.match((await resume).postData()!, /"position":"100000"/);
  await page.getByRole("button", { name: "Jump to latest (2 new)" }).click();
  await row(page, 100002).waitFor();
  assert.equal(await row(page, 100000).count(), 1);
  assert.equal(await page.getByText("One", { exact: true }).count(), 1);
  assert.equal(await page.getByText("Two", { exact: true }).count(), 1);
}

await test("Watch pages and resumes an isolated Pi transcript", { timeout: 120000 }, async t => {
  const box = fixture();
  t.after(box.clean);
  box.build();
  const daemon = await box.start();
  let stop = daemon.stop;
  t.after(() => stop());
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const desktop = await browser.newPage({ viewport: { width: 1280, height: 800 }, colorScheme: "light" });
  const path = await seed(desktop, box, daemon.origin);
  const agent = await measure(desktop, daemon.origin, 1280);
  await desktop.getByRole("link", { name: "Dashboard", exact: true }).click();
  const worker = desktop.getByRole("link", { name: /^Watch t1-/ });
  assert.equal(await worker.getAttribute("href"), agent);
  await worker.click();
  await row(desktop, 100000).waitFor();
  await desktop.goBack();
  await worker.waitFor();
  const phone = await browser.newPage({
    viewport: { width: 360, height: 720 }, colorScheme: "dark", hasTouch: true, isMobile: true,
  });
  assert.equal(await measure(phone, daemon.origin, 360), agent);
  await reconnect(phone, path);
  assert.match(box.cli("status"), /stalled/);
  await daemon.stop();
  await phone.locator('[data-status="Reconnecting"]').waitFor();
  appendFileSync(path, line("After restart"));
  const resumed = await box.start(false, new URL(daemon.origin).port);
  stop = resumed.stop;
  await phone.getByText("After restart", { exact: true }).waitFor();
  assert.equal(await row(phone, 100002).count(), 1);
  const session = await phone.context().newCDPSession(phone);
  await session.send("Page.setWebLifecycleState", { state: "frozen" });
  appendFileSync(path, line("While suspended"));
  await session.send("Page.setWebLifecycleState", { state: "active" });
  await phone.getByText("While suspended", { exact: true }).waitFor();
  assert.equal(await row(phone, 100003).count(), 1);
  await phone.context().setOffline(true);
  await phone.locator('[data-status="Offline"]').waitFor();
  writeFileSync(path, line("Replacement") + JSON.stringify({
    type: "message", message: { role: "toolResult", toolName: "read", content: "<b>Plain text</b>" },
  }) + "\n");
  await phone.context().setOffline(false);
  await phone.getByText("Replacement", { exact: true }).waitFor();
  await phone.getByText("Output", { exact: true }).press("Enter");
  await phone.getByText("<b>Plain text</b>", { exact: true }).waitFor();
  assert.equal(await phone.getByRole("article").count(), 2);
  assert.equal(new URL(phone.url()).searchParams.get("agent"), new URL(agent, daemon.origin).searchParams.get("agent"));
});
