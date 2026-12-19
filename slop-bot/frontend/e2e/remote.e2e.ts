import assert from "node:assert/strict";
import { once } from "node:events";
import { connect, createServer } from "node:net";
import { test } from "node:test";
import { chromium, type Page } from "playwright";
import { build } from "vite";
import { fixture } from "./fixture.ts";
import { gateway, origin } from "./gateway.ts";
import type * as Activity from "./activity.ts";

// Model an SSH local forward without a login, sshd or a second machine.
// Map the browser's same-port URL to the relay's ephemeral local socket.
async function forwarded(backend: string) {
  const { port } = new URL(backend);
  let forwardedBytes = 0;
  const relay = createServer(socket => {
    const target = connect(Number(port), "127.0.0.1");
    socket.on("data", chunk => { forwardedBytes += chunk.length; });
    socket.on("error", () => target.destroy());
    target.on("error", () => socket.destroy());
    socket.pipe(target).pipe(socket);
  });
  relay.listen(0, "127.0.0.1");
  await once(relay, "listening");
  try {
    const addr = relay.address();
    assert.ok(addr && typeof addr === "object");
    const browser = await chromium.launch({
      args: [`--host-resolver-rules=MAP localhost:${port} 127.0.0.1:${addr.port}`],
    });
    try {
      const page = await browser.newPage();
      await page.goto("http://localhost:" + port);
      await page.getByText("Connected", { exact: true }).waitFor();
      assert.ok(forwardedBytes > 0);
      assert.equal((await page.goto("http://127.0.0.1:" + addr.port))?.status(), 403);
    } finally {
      await browser.close();
    }
  } finally {
    relay.close();
  }
}

async function denied(page: Page, backend: string) {
  const paths = ["/", "/worker.js", "/api/slopbot.web.v1.WebService/GetCapabilities",
    "/media/attachments/file/content", "/terminal/session"];
  await Promise.all(paths.map(async path => {
    const probe = await page.context().newPage();
    assert.equal(await (await probe.goto(backend + path))?.text(), "network denied");
    assert.equal(await (await probe.goto(origin + path))?.text(), "gateway denied");
    await probe.close();
  }));
  await page.goto(origin);
  assert.equal(await page.evaluate(async () => (await fetch("/api/slopbot.web.v1.WebService/GetCapabilities", {
    method: "POST", headers: { "Connect-Protocol-Version": "1", "Content-Type": "application/json" }, body: "{}",
  })).status), 403);
  await page.evaluate(() => new Promise<void>(resolve => {
    new WebSocket("wss://" + location.host + "/terminal/session").addEventListener("error", () => resolve());
  }));
}

async function streamCheck(page: Page, box: ReturnType<typeof fixture>, drop: () => void) {
  // Exercise the generated client in the browser independently of which
  // screens in the packaged UI currently subscribe to activity.
  const bundle = await build({
    configFile: false, logLevel: "silent",
    build: { write: false, lib: { entry: "e2e/activity.ts", name: "activity", formats: ["iife"] } },
  });
  assert.ok(Array.isArray(bundle));
  const client = await page.evaluateHandle<typeof Activity>(bundle[0].output[0].code + "\nactivity");
  const stream = await client.evaluateHandle(api => api.follow());
  box.cli("concurrency", "set", "max_live=20");
  const first = await stream.evaluate(s => s.nextEvent());
  assert.equal(first.kind, "concurrency.changed");
  drop();
  await assert.rejects(stream.evaluate(s => s.nextEvent()), /network|fetch|terminated|protocol/i);
  box.cli("concurrency", "set", "max_live=21");
  const resumed = await client.evaluateHandle((api, after) => api.follow(after), first.seq);
  const second = await resumed.evaluate(s => s.nextEvent());
  assert.equal(second.kind, first.kind);
  assert.ok(second.seq > first.seq);
  await resumed.evaluate(s => s.close());
}

async function checkUpdate(page: Page) {
  assert.ok(await page.evaluate(() => caches.has("slop-bot-static-old")));
  await page.evaluate(async () => { await (await navigator.serviceWorker.ready).update(); });
  await page.waitForFunction(async () => Boolean((await navigator.serviceWorker.ready).waiting));
  assert.ok(await page.evaluate(() => caches.has("slop-bot-static-old")));
  const next = await page.context().newPage();
  await page.close();
  await next.goto(origin);
  await next.waitForFunction(async () => !await caches.has("slop-bot-static-old"));
  await next.reload();
  await next.getByText("Connected", { exact: true }).waitFor();
  assert.ok(await next.evaluate(() => Boolean(navigator.serviceWorker.controller)));
  const cdp = await next.context().newCDPSession(next);
  assert.deepEqual((await cdp.send("Page.getInstallabilityErrors")).installabilityErrors, []);
  return next;
}

async function checkMedia(page: Page) {
  const result = await page.evaluate(async () => {
    const upload = await fetch("/media/attachments", {
      method: "POST", body: "sample", headers: { "Content-Type": "application/octet-stream", "X-File-Name": "sample.txt" },
    });
    if (upload.status !== 201) throw new Error("Upload failed: " + upload.status);
    const { id } = await upload.json();
    const file = await fetch("/media/attachments/" + id + "/content", { headers: { Range: "bytes=1-3" } });
    return [file.status, await file.text()];
  });
  assert.deepEqual(result, [206, "amp"]);
}

await test("remote browser through an isolated HTTPS gateway", { timeout: 120000 }, async t => {
  const box = fixture();
  let stop: (() => Promise<void>) | undefined;
  t.after(async () => { await stop?.(); box.clean(); });
  box.build();
  const daemon = await box.start(false, "0", origin);
  stop = daemon.stop;
  await forwarded(daemon.origin);
  const proxy = await gateway(box.home, daemon.origin);
  t.after(() => proxy.close());
  const browser = await chromium.launch({ args: proxy.args });
  t.after(() => browser.close());
  const guest = await (await browser.newContext()).newPage();
  await assert.rejects(guest.goto(origin), /ERR_TUNNEL_CONNECTION_FAILED/);
  proxy.state.admitted = true;
  await denied(guest, daemon.origin);
  assert.equal(proxy.state.upgradesDenied, 1);
  const context = await browser.newContext({ viewport: { width: 360, height: 720 }, isMobile: true, colorScheme: "dark" });
  await context.addCookies([proxy.cookie]);
  const page = await context.newPage();
  page.setDefaultTimeout(10000);
  await page.goto(origin);
  await page.getByText("Connected", { exact: true }).waitFor();
  assert.ok(await page.evaluate(() => isSecureContext));
  await page.waitForFunction(async () => Boolean((await navigator.serviceWorker.getRegistration())?.active));
  await page.reload();
  await page.getByText("Connected", { exact: true }).waitFor();
  proxy.state.oldWorker = false;
  const updated = await checkUpdate(page);
  await streamCheck(updated, box, () => proxy.disconnect());
  await checkMedia(updated);
  proxy.state.offline = true;
  await updated.reload();
  const retry = updated.getByRole("button", { name: "Try again" });
  await retry.waitFor();
  proxy.state.offline = false;
  await retry.press("Enter");
  await updated.getByText("Connected", { exact: true }).waitFor();
});
