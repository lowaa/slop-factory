import assert from "node:assert/strict";
import { readFileSync, renameSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import { chromium, type Page } from "playwright";
import { fixture } from "./fixture.ts";

const button = (page: Page, name: string) => page.getByRole("button", { name, exact: true });

// Only the scripted worker inherits its CLI identity. Run the publication
// from inside that worktree when the selected worker gets the message.
function publisher(home: string) {
  const pi = join(home, "bin", "pi");
  renameSync(pi, pi + "-peer");
  writeFileSync(pi, `#!/bin/sh
set -eu
while IFS= read -r line; do
  case "$line" in
    *"publish pair"*"staged"*)
      printf '%s\\n' '# First result' '' '<script>alert(1)</script>' '' '[bad](javascript:alert)' '![remote](https://example.invalid/pixel)' > result.md
      slop-bot artifact add --file result.md --title Report.md >/dev/null
      printf '# Second result' > result.md
      slop-bot artifact add --file result.md --title Report.md >/dev/null
      ;;
    *"Revise the first one"*)
      printf '%s' "$line" > received
      slop-bot status set "Received feedback" >/dev/null
      ;;
  esac
  printf '%s\\n' "$line"
done | pi-peer "$@"
`, { mode: 0o700 });
}

async function upload(page: Page) {
  const picker = page.getByLabel("Choose files");
  await page.context().setOffline(true);
  await picker.setInputFiles({ name: "sample.txt", buffer: Buffer.from("Sample"), mimeType: "text/plain" });
  await page.getByText(/Upload unconfirmed/).waitFor();
  await page.context().setOffline(false);
  await button(page, "Retry upload").click();
  await page.getByText("sample.txt · My upload").waitFor();
  await button(page, "Send").press("Enter");
  await page.getByRole("button", { name: /^File .*staged/ }).waitFor();
  await button(page, "Files").click();
  await page.getByRole("button", { name: /^sample.txt/ }).click();
  await page.locator(".file-preview").getByText("Sample").waitFor();
  await page.getByLabel("Send a copy to").selectOption({ index: 1 });
  await button(page, "Message worker").click();
  await page.getByLabel("Worker message").fill("publish pair");
  await button(page, "Send to worker").click();
  await page.getByText(/Accepted for .*staged/).waitFor();
}

async function review(page: Page, id: string, agent: string) {
  await button(page, "Results").tap();
  await page.getByRole("button", { name: /^Report.md · v2/ }).waitFor();
  await page.getByRole("button", { name: /^Report.md · v1/ }).tap();
  await page.getByRole("heading", { name: "First result" }).waitFor();
  assert.equal(await page.locator(".file-preview :is(script,img,[href^='javascript:'])").count(), 0);
  const path = "/media/tickets/1/" + id;
  assert.equal(await page.getByRole("link", { name: "Download" }).getAttribute("href"), path + "/download");
  assert.equal(await page.evaluate(async url => (await fetch(url)).status, path.replace("/1/", "/2/") + "/content"), 404);
  assert.ok(await page.locator("dialog").evaluate(node => node.scrollWidth <= node.clientWidth));
  await button(page, "Give feedback").tap();
  await page.getByLabel("Worker message").fill("Revise the first one");
  const receipt = page.waitForResponse("**/SendMessage");
  await button(page, "Send to worker").tap();
  const response = await receipt;
  assert.equal(response.status(), 200);
  assert.ok((await response.body()).includes(id), "delivery receipt includes the exact revision ID");
  assert.ok(response.request().postDataBuffer()?.includes(agent));
  await page.getByText("Accepted for " + agent + " · staged").waitFor();
  await page.keyboard.press("Escape");
  await button(page, "Refresh files").waitFor();
  await button(page, "Close").tap();
  await button(page, "Back to work").tap();
  await button(page, "Files").waitFor();
  const cached = await page.evaluate(async () => {
    await navigator.serviceWorker.ready;
    return Promise.all((await caches.keys()).map(async name => (await (await caches.open(name)).keys()).map(r => r.url)));
  });
  assert.ok(cached.flat().length);
  assert.ok(cached.flat().every(url => new URL(url).pathname.startsWith("/assets/")));
}

async function seek(page: Page, recording: string) {
  // Use the synthetic desktop session for real playback. Pad the tail to
  // exercise a separate late byte range beyond the text and image limits.
  const video = Buffer.concat([readFileSync(recording), Buffer.alloc(8 * 1024 * 1024), Buffer.from("end")]);
  await page.getByLabel("Choose files").setInputFiles({ name: "clip.webm", mimeType: "video/webm", buffer: video });
  await page.getByText("clip.webm · My upload").waitFor();
  await button(page, "Files").tap();
  await page.getByRole("button", { name: /^clip.webm/ }).tap();
  const player = page.locator("video");
  await page.waitForFunction(() => (document.querySelector("video")?.readyState ?? 0) >= 1);
  const range = await player.evaluate(async (node: HTMLVideoElement) => {
    const seeked = new Promise<void>(resolve => node.addEventListener("seeked", () => resolve(), { once: true }));
    node.currentTime = node.duration / 2;
    await seeked;
    const result = await fetch(node.currentSrc, { headers: { Range: "bytes=-3" } });
    return [node.currentTime > 0, result.status, result.headers.get("cache-control"), await result.text()];
  });
  assert.deepEqual(range, [true, 206, "no-store", "end"]);
}

await test("files survive restart and feedback targets the reviewed publication", { timeout: 120000 }, async t => {
  const box = fixture();
  box.build();
  publisher(box.home);
  let daemon = await box.start();
  t.after(async () => { await daemon.stop(); box.clean(); });
  box.cli("ticket", "create", "--title", "Publish", "--repo", "sample", "--assign", "--status", "open");
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const desktop = await browser.newPage({ colorScheme: "light", recordVideo: { dir: box.home } });
  desktop.setDefaultTimeout(10000);
  await desktop.goto(daemon.origin);
  await button(desktop, "Create conversation").click();
  await desktop.waitForFunction(async () => {
    const result = await fetch("/api/slopbot.web.v1.WebService/GetDashboard", {
      method: "POST", headers: { "Connect-Protocol-Version": "1", "Content-Type": "application/json" }, body: "{}",
    });
    return (await result.json()).agents?.[0]?.state === "stalled";
  });
  await upload(desktop);
  await desktop.waitForFunction(async () => {
    const result = await fetch("/api/slopbot.web.v1.MediaService/ListMedia", {
      method: "POST", headers: { "Connect-Protocol-Version": "1", "Content-Type": "application/json" }, body: '{"ticket":"1"}',
    });
    return (await result.json()).items?.length === 2;
  });
  await desktop.close();
  await daemon.stop();
  daemon = await box.start();
  const [first, second] = JSON.parse(box.cli("artifact", "list", "--ticket", "1", "--json"));
  assert.equal(first.revision, 1);
  assert.equal(second.revision, 2);
  assert.notEqual(first.id, second.id);
  const phone = await browser.newPage({ colorScheme: "dark", isMobile: true, hasTouch: true, viewport: { width: 360, height: 720 } });
  phone.setDefaultTimeout(10000);
  await phone.goto(daemon.origin + "/?view=chat&chat=1&ticket=1");
  await review(phone, first.id, first.agent);
  await phone.waitForFunction(async () => {
    const result = await fetch("/api/slopbot.web.v1.WebService/GetDashboard", {
      method: "POST", headers: { "Connect-Protocol-Version": "1", "Content-Type": "application/json" }, body: "{}",
    });
    return (await result.json()).agents?.[0]?.note === "Received feedback";
  });
  const received = readFileSync(join(box.home, "workspace", "t1-sample", "received"), "utf8");
  assert.ok(received.includes(first.id));
  assert.ok(!received.includes(second.id));
  await seek(phone, await desktop.video()!.path());
});
