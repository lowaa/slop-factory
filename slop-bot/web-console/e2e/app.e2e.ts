import { retention } from "./retention.ts";
import { decisions, missingTool } from "./attention.ts";
import assert from "node:assert/strict";
import { chromium, type Page } from "playwright";
import { scenario, stepTimeout } from "./fixture.ts";
import { desktopWork, mobileWork, seedWork } from "./dashboard.ts";
import { createAndRetry, phoneComment } from "./management.ts";
import { startVite } from "./proxy.ts";

const rpc = "/api/slopbot.web.v1.WebService/GetCapabilities";

async function connected(page: Page, origin: string, path = "/manage/") {
  page.setDefaultTimeout(stepTimeout);
  const errors: Error[] = [];
  page.on("pageerror", error => errors.push(error));
  const response = page.waitForResponse(r => r.url().endsWith(rpc) && r.request().method() === "POST");
  await page.goto(origin + path);
  const capabilities = await response;
  assert.equal(capabilities.status(), 200);
  assert.equal(capabilities.headers()["cache-control"], "no-store");
  await page.getByText("Connected", { exact: true }).waitFor();
  assert.deepEqual(errors, []);
  const cross = await page.request.post(new URL(rpc, origin).href, {
    headers: { Origin: "http://foreign.invalid", "Connect-Protocol-Version": "1" }, data: {},
  });
  assert.ok([403, 404].includes(cross.status()));
}

async function checkCaches(page: Page) {
  const expected = await page.evaluate(() => {
    return Array.from(document.querySelectorAll<HTMLScriptElement | HTMLLinkElement>("script[src], link[rel=stylesheet], link[rel=modulepreload]"),
      element => element instanceof HTMLScriptElement ? element.src : element.href);
  });
  await page.evaluate(async () => { await navigator.serviceWorker.ready; });
  const session = await page.context().newCDPSession(page);
  const { installabilityErrors } = await session.send("Page.getInstallabilityErrors");
  assert.deepEqual(installabilityErrors, []);
  await page.reload();
  await page.getByText("Connected", { exact: true }).waitFor();
  const cached = await page.evaluate(async () => {
    if (!navigator.serviceWorker.controller) throw new Error("No service worker");
    await Promise.all(["/?draft=private", "/media/artifact", "/api/transcript", "/assets/fake.js"]
      .map(url => fetch(url)));
    const names = await caches.keys();
    const entries = await Promise.all(names.map(async name => (await caches.open(name)).keys()));
    const urls = entries.flat().map(request => request.url);
    return { urls, names };
  });
  assert.ok(cached.names.includes("unrelated"));
  assert.ok(!cached.names.includes("slop-bot-static-old"));
  assert.ok(expected.length >= 2);
  assert.deepEqual(cached.urls.toSorted(), expected.toSorted());
  for (const url of expected) assert.match(url, /\/assets\/(?!terminal-|landing-)[\w-]+\.(css|js)$/);
}

await scenario("Go distribution and Vite both connect to the isolated daemon", async (t, box) => {
  let stop: (() => Promise<void>) | undefined;
  t.after(async () => {
    await stop?.();
  });
  const external = process.argv.includes("--external");
  const daemon = await box.start(external);
  stop = daemon.stop;
  seedWork(box);
  const browser = await chromium.launch();
  t.after(() => browser.close());
  if (external) {
    const remote = await browser.newPage({ hasTouch: true, isMobile: true, viewport: { width: 360, height: 720 } });
    await connected(remote, daemon.origin);
    assert.equal(await remote.evaluate(() => window.isSecureContext), false);
    const alert = remote.getByRole("alert").filter({ hasText: "No login" });
    assert.match(await alert.innerText(), /developer access/);
    const mark = remote.getByRole("button", { name: "No login" });
    await mark.tap();
    await remote.locator(":popover-open").getByText(/developer access/).waitFor();
    await mark.tap();
    await remote.route("**/GetCapabilities", route => route.abort());
    await remote.reload();
    const retry = remote.getByRole("button", { name: "Try again" });
    await retry.waitFor();
    assert.equal(await alert.isVisible(), true);
    await remote.unroute("**/GetCapabilities");
    await retry.click();
    await remote.getByText("Connected", { exact: true }).waitFor();
    await remote.getByRole("link", { name: "Open navigation" }).click();
    assert.equal(await mark.isVisible(), true);
    await mobileWork(remote, box);
    return;
  }
  const vite = await startVite(daemon.origin);
  t.after(() => vite.close());
  const page = await browser.newPage({ colorScheme: "light" });
  await page.goto(daemon.origin + "/manifest.webmanifest");
  await page.evaluate(async () => {
    await caches.open("slop-bot-static-old");
    await caches.open("unrelated");
  });
  await connected(page, daemon.origin);
  await checkCaches(page);
  await desktopWork(page, box);
  const id = await createAndRetry(page, box);
  const phone = await browser.newPage({ hasTouch: true, viewport: { width: 360, height: 720 }, colorScheme: "dark" });
  const hmr = phone.waitForEvent("websocket");
  await connected(phone, vite.origin);
  assert.ok((await hmr).url().startsWith(vite.origin.replace("http:", "ws:")));
  await phone.getByRole("link", { name: "Open navigation" }).press("Enter");
  await phone.getByRole("link", { name: "Settings" }).press("Enter");
  await phone.getByLabel("System").waitFor();
  await phoneComment(phone, box, id);
  await decisions(page, phone, box, { origin: daemon.origin, async restart() {
    await daemon.stop();
    const resumed = await box.start(false, new URL(daemon.origin).port);
    stop = resumed.stop;
  } });
  await retention(page, box, true);
  await retention(phone, box, false);
}, { require: missingTool });
