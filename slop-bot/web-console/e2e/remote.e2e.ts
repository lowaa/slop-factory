import assert from "node:assert/strict";
import { once } from "node:events";
import { connect, createServer } from "node:net";
import type { TestContext } from "node:test";
import { chromium, type Page } from "playwright";
import { audio } from "./speech.ts";
import { terminalPeer } from "./terminal.ts";
import { eventually, network, scenario, stepTimeout, type Fixture } from "./fixture.ts";
import { gateway, origin, voiceOrigin } from "./gateway.ts";
import { SlopVoice } from "./slop_voice.ts";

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
      await page.goto("http://localhost:" + port + "/manage/");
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

async function denied(page: Page, base: string, reason: string, { paths, terminal }: { paths: string[]; terminal: string }) {
  await page.goto(base);
  const results = await page.evaluate(async urls => {
    const rpc = "/api/slopbot.web.v1.WebService/";
    const requests = [
      ...urls.map(url => fetch(url)),
      ...["GetCapabilities", "GetTerminal", "FollowActivity"].map(method => fetch(rpc + method, {
        method: "POST", headers: { "Connect-Protocol-Version": "1", "Content-Type": "application/json" }, body: "{}",
      })),
      fetch("/media/attachments", {
        method: "POST", body: "sample", headers: { "Content-Type": "application/octet-stream", "X-File-Name": "sample.txt" },
      }),
    ];
    return Promise.all(requests.map(async request => {
      const response = await request;
      return { path: new URL(response.url).pathname, status: response.status, body: await response.text() };
    }));
  }, paths);
  for (const result of results) {
    assert.equal(result.status, 403, result.path);
    assert.equal(result.body, reason, result.path);
  }
  await page.evaluate(path => new Promise<void>((resolve, reject) => {
    const ws = new WebSocket(path);
    ws.addEventListener("open", () => { ws.close(); reject(new Error("Guest terminal opened")); });
    ws.addEventListener("error", () => resolve());
  }), terminal);
}

async function streamCheck(page: Page, box: Fixture, drop: () => void) {
  const snapshot = (max: string) => page.waitForResponse(async response =>
    response.url().endsWith("/GetDashboard") && response.ok() && (await response.json()).maxLive === max);
  const live = snapshot("20");
  box.cli("concurrency", "set", "max_live=20");
  const { cursor } = await (await live).json();
  assert.ok(BigInt(cursor) > 0n);

  const resumed = page.waitForRequest("**/FollowActivity");
  const fresh = snapshot("21");
  drop();
  box.cli("concurrency", "set", "max_live=21");
  assert.ok((await resumed).postData()?.includes(`"after":"${cursor}"`));
  assert.ok(BigInt((await (await fresh).json()).cursor) > BigInt(cursor));
  await page.getByText("Connected", { exact: true }).waitFor();
}

async function checkUpdate(page: Page) {
  assert.ok(await page.evaluate(() => caches.has("slop-bot-static-old")));
  await page.evaluate(async () => { await (await navigator.serviceWorker.ready).update(); });
  await eventually(() => page.evaluate(async () => Boolean((await navigator.serviceWorker.ready).waiting)), true);
  assert.ok(await page.evaluate(() => caches.has("slop-bot-static-old")));
  const next = await page.context().newPage();
  const session = await next.context().newCDPSession(next);
  const workers = new Map<string, string>();
  session.on("ServiceWorker.workerVersionUpdated", ({ versions }) => {
    for (const { versionId, status } of versions) workers.set(versionId, status);
  });
  await session.send("ServiceWorker.enable");
  const waiting = () => [...workers].find(([, status]) => status === "installed")?.[0];
  await eventually(async () => Boolean(waiting()), true);
  const update = waiting()!;
  await page.close();
  // Opened while the closed tab still unloads, this one would join it on the
  // old worker and hold the update back.
  await eventually(async () => workers.get(update), "activated");
  await next.goto(origin + "/manage/");
  assert.equal(await next.evaluate(() => caches.has("slop-bot-static-old")), false);
  // Wait for the initial checkpoint's refresh before changing the limit.
  await next.getByText("Connected", { exact: true }).waitFor();
  let following = false;
  const refresh = next.waitForResponse(response => {
    if (response.url().endsWith("/FollowActivity")) following = true;
    return following && response.url().endsWith("/GetDashboard");
  });
  await next.reload();
  await refresh;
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
    return { status: file.status, body: await file.text(), id };
  });
  assert.equal(result.status, 206);
  assert.equal(result.body, "amp");
  return "/media/attachments/" + result.id + "/content";
}

async function handBack(page: Page, box: Fixture, base = origin, ticket = 1) {
  const button = (name: string) => page.getByRole("button", { name, exact: true });
  box.cli("ticket", "create", "--title", "Remote worker", "--repo", "sample", "--assign", "--status", "open");
  await page.goto(base + "/?view=watch");
  await page.getByRole("link", { name: new RegExp(`#${ticket} · stalled`) }).tap();
  const upgrade = page.waitForEvent("websocket");
  await button("Take control").tap();
  const terminal = new URL((await upgrade).url());
  assert.equal(terminal.origin, base.replace("http", "ws"));
  await page.getByText("This tab has control").waitFor();
  await button("Keyboard").tap();
  await page.keyboard.type("remote");
  await page.keyboard.press("Enter");
  await page.locator(".xterm-rows").getByText(/Read remote/).waitFor();
  await button("Detach and hand back").tap();
  await page.getByText("Control returned. Worker resumed.").waitFor();
  return terminal.pathname;
}

async function dictate(page: Page) {
  const mic = await audio(page);
  await page.goto(origin + "/manage/");
  await mic.button("Create conversation").tap();
  await mic.open();
  await mic.button("Dictate").tap();
  await mic.recording();
  await mic.say("Remote draft");
  assert.equal(await page.getByLabel("Message", { exact: true }).inputValue(), "Remote draft");
}

// What the page can't do to the other address, sent with its cookies. The
// browser keeps the answers from the page, so the gateway reports them.
async function refusedByOther(page: Page, other: string, answers: string[]) {
  const calls = [
    { path: "/api/slopbot.web.v1.WebService/GetCapabilities", method: "POST" },
    { path: "/api/slopbot.v1.TicketService/ListTickets", method: "POST" },
    { path: "/kanban/", method: "GET" },
  ];
  answers.length = 0;
  await page.evaluate(([base, requests]) => Promise.all(requests.map(({ path, method }) =>
    fetch(base + path, { method, mode: "no-cors", credentials: "include", ...(method === "POST" && { body: "{}" }) }).catch(() => undefined))),
  [other, calls] as const);
  assert.deepEqual(answers.toSorted(), calls.map(({ path, method }) => `${method} ${path} 403`).toSorted());
  await page.evaluate(url => new Promise<void>((resolve, reject) => {
    const ws = new WebSocket(url);
    ws.addEventListener("open", () => { ws.close(); reject(new Error("The other address's terminal opened")); });
    ws.addEventListener("error", () => resolve());
  }), other.replace("http", "ws") + "/terminal/any");
}

async function shownImage(page: Page, path: string) {
  // An element's request carries no Origin, as a preview's doesn't.
  return page.evaluate(src => new Promise<number>(resolve => {
    const image = new Image();
    image.addEventListener("load", () => resolve(image.naturalWidth));
    image.addEventListener("error", () => resolve(0));
    image.src = src;
  }), path);
}

async function uploadPixel(page: Page) {
  return page.evaluate(async () => {
    const canvas = document.createElement("canvas");
    canvas.width = canvas.height = 1;
    const blob = await new Promise<Blob | null>(accept => { canvas.toBlob(accept, "image/png"); });
    const upload = await fetch("/media/attachments", {
      method: "POST", body: blob, headers: { "Content-Type": "application/octet-stream", "X-File-Name": "pixel.png" },
    });
    return "/media/attachments/" + (await upload.json()).id + "/content";
  });
}

// Each address has a Slop Voice address of its own, which its pages alone may
// call. Without HTTPS there is no microphone, and the page says what to do.
async function voiceAt(page: Page, base: string, [own, other]: string[]) {
  await page.goto(base + "/manage/?view=settings&menu=open");
  await page.getByRole("link", { name: "Voice" }).waitFor();
  // Slop Voice itself would answer either page.
  const answered = (url: string) => page.evaluate(address => fetch(address + "/slopvoice.v1.VoiceService/GetReadiness", {
    method: "POST", headers: { "Connect-Protocol-Version": "1", "Content-Type": "application/proto" },
  }).then(response => response.ok, () => false), url);
  assert.equal(await answered(own), true, own);
  assert.equal(await answered(other), false, other);
  const id = await page.evaluate(async () => {
    const response = await fetch("/api/slopbot.web.v1.ChatService/CreateChat", {
      method: "POST", headers: { "Connect-Protocol-Version": "1", "Content-Type": "application/json" },
      body: JSON.stringify({ requestId: String(Math.random()).slice(2).padEnd(32, "0"), title: "Voice", scope: { kind: "global" }, settings: {} }),
    });
    return (await response.json()).chat.id;
  });
  await page.goto(`${base}/manage/?view=voice&chat=${id}`);
  const secure = base.startsWith("https:");
  await page.getByText(secure ? "The microphone is off." : /only on a secure page.*starts with https:/).waitFor();
  assert.equal(await page.getByRole("button", { name: "Hold to talk" }).count(), secure ? 1 : 0);
}

async function bothAddresses(t: TestContext, box: Fixture) {
  let stop: (() => Promise<void>) | undefined;
  t.after(async () => { await stop?.(); });
  terminalPeer(box);
  // Its port is part of the config of a Slop Voice at each address.
  const first = await box.start(true, "0", origin);
  const { port } = new URL(first.origin);
  await first.stop();
  const direct = `http://${network}:${port}`;
  const voice = new SlopVoice(box, [origin, direct], "0.0.0.0");
  t.after(() => voice.stop());
  const { port: voicePort } = new URL(await voice.start());
  const directVoice = `http://${network}:${voicePort}`;
  box.options.voice = { [origin]: voiceOrigin, [direct]: directVoice };
  const daemon = await box.start(true, port, origin);
  stop = daemon.stop;
  const health = box.cli("health");
  assert.ok(health.includes("this machine's network addresses") && health.includes("web " + origin), health);
  const proxy = await gateway(box.home, "http://127.0.0.1:" + port, network);
  t.after(() => proxy.close());
  proxy.state.admitted = true;
  proxy.state.oldWorker = false;
  proxy.state.voice = "http://127.0.0.1:" + voicePort;
  const browser = await chromium.launch({ args: proxy.args });
  t.after(() => browser.close());
  const context = await browser.newContext({ viewport: { width: 360, height: 720 }, isMobile: true, hasTouch: true });
  context.setDefaultTimeout(stepTimeout);
  // The gateway lets the other address's requests in, so that the refusals
  // are the daemon's.
  const cookie = { ...proxy.cookie, sameSite: "None" as const };
  await context.addCookies([cookie]);
  for (const [base, secure] of [[origin, true], [direct, false]] as const) {
    /* oxlint-disable no-await-in-loop -- one address, then the other */
    const page = await context.newPage();
    await page.goto(base + "/manage/");
    await page.getByText("Connected", { exact: true }).waitFor();
    assert.equal(await page.evaluate(() => isSecureContext), secure);
    assert.equal(await page.evaluate(() => Boolean(navigator.mediaDevices)), secure);
    const pixel = await uploadPixel(page);
    assert.equal(await shownImage(page, pixel), 1, base);
    assert.equal(await page.evaluate(async () => (await fetch("/api/slopbot.v1.TicketService/ListTickets", {
      method: "POST", body: "{}", headers: { "Content-Type": "application/json", "Connect-Protocol-Version": "1" },
    })).status), 200);
    await handBack(page, box, base, secure ? 1 : 2);
    await voiceAt(page, base, secure ? [voiceOrigin, directVoice] : [directVoice, voiceOrigin]);
    if (!secure) {
      // Console's own content policy already stops its pages. Without it the
      // daemon must. The other way round, no browser lets an HTTPS page call
      // plain HTTP.
      const lax = await browser.newContext({ bypassCSP: true });
      lax.setDefaultTimeout(15000);
      await lax.addCookies([cookie]);
      const foreign = await lax.newPage();
      await foreign.goto(direct);
      await refusedByOther(foreign, origin, proxy.state.answers);
      assert.equal(await shownImage(foreign, origin + pixel), 0);
      await lax.close();
    }
    await page.close();
    /* oxlint-enable no-await-in-loop */
  }
}

if (process.argv.includes("--external")) {
  await scenario("an HTTPS address and a network address at the same time", bothAddresses);
} else await scenario("remote browser through an isolated HTTPS gateway", async (t, box) => {
  let stop: (() => Promise<void>) | undefined;
  t.after(async () => { await stop?.(); });
  terminalPeer(box);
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
  const context = await browser.newContext({ viewport: { width: 360, height: 720 }, isMobile: true, hasTouch: true, colorScheme: "dark" });
  context.setDefaultTimeout(stepTimeout);
  await context.addCookies([proxy.cookie]);
  const page = await context.newPage();
  await page.goto(origin + "/manage/");
  await page.getByText("Connected", { exact: true }).waitFor();
  assert.ok(await page.evaluate(() => isSecureContext));
  await eventually(() => page.evaluate(async () => Boolean((await navigator.serviceWorker.getRegistration())?.active)), true);
  await page.reload();
  await page.getByText("Connected", { exact: true }).waitFor();
  proxy.state.oldWorker = false;
  const updated = await checkUpdate(page);
  await streamCheck(updated, box, () => proxy.disconnect());
  const file = await checkMedia(updated);
  proxy.state.offline = true;
  await updated.reload();
  const retry = updated.getByRole("button", { name: "Try again" });
  await retry.waitFor();
  proxy.state.offline = false;
  await retry.press("Enter");
  await updated.getByText("Connected", { exact: true }).waitFor();
  await dictate(updated);
  const terminal = await handBack(updated, box);
  const asset = await updated.evaluate(() => new URL(document.querySelector<HTMLScriptElement>("script[src]")!.src).pathname);
  const paths = ["/", "/worker.js", "/manifest.webmanifest", asset, file, file.replace(/content$/, "download"), terminal];
  await denied(guest, daemon.origin, "network denied", { paths, terminal });
  await denied(guest, origin, "gateway denied", { paths, terminal });
  assert.equal(proxy.state.upgradesDenied, 1);
});
