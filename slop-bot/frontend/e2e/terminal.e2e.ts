import assert from "node:assert/strict";
import { renameSync, symlinkSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import { chromium, type Page } from "playwright";
import { executable, fixture } from "./fixture.ts";

function script(box: ReturnType<typeof fixture>) {
  const pi = join(box.home, "bin", "pi");
  symlinkSync(executable("stty"), join(box.home, "bin", "stty"));
  renameSync(pi, pi + "-rpc");
  writeFileSync(pi, `#!/bin/sh
if [ "$1" != "--session" ]; then exec "$0-rpc" "$@"; fi
[ -t 0 ] || exit 1
printf '\\033]52;c;d3Jvbmc=\\007\\033]8;;https://example.invalid\\007label\\033]8;;\\007\\033[6nReady\\n'
while IFS= read -r line; do
  printf 'Read %s (%s)\\n' "$line" "$(stty size)"
done
`, { mode: 0o700 });
}

const button = (page: Page, name: string) => page.getByRole("button", { name, exact: true });
const control = (page: Page) => page.getByText("This tab has control");

const output = (page: Page, text: RegExp) => page.locator(".xterm-rows").getByText(text).first();
const returned = (page: Page) => page.getByText("Control returned. Worker resumed.");

async function keyboard(page: Page) {
  await control(page).waitFor();
  await output(page, /labelReady/).waitFor();
  assert.equal(await page.locator("dialog a").count(), 0);
  assert.equal(await page.evaluate(() => navigator.clipboard.readText()), "unchanged");
  assert.equal(await page.locator(".terminal-screen style").evaluateAll(nodes =>
    nodes.every(style => style instanceof HTMLStyleElement && style.sheet !== null)), true);
  await button(page, "Keyboard").press("Enter");
  await page.keyboard.type("test");
  await page.keyboard.press("Enter");
  await output(page, /Read test/).waitFor();
  await page.keyboard.press("Tab");
  assert.ok(await page.evaluate(() => !document.activeElement?.matches(".xterm-helper-textarea")));
  await page.evaluate(() => navigator.clipboard.writeText("line\nother"));
  await button(page, "Keyboard").click();
  await page.keyboard.press("Control+v");
  await page.getByText(/Remove line breaks/).waitFor();
  assert.ok(await button(page, "Send without Enter").isDisabled());
  await button(page, "Cancel").click();
  await button(page, "Keyboard").click();
  await page.keyboard.type("next");
  await page.keyboard.press("Enter");
  await output(page, /Read next/).waitFor();
  assert.doesNotMatch(await page.locator(".xterm-rows").innerText(), /line|other/);
}

async function mobile(page: Page) {
  await control(page).waitFor();
  await button(page, "Type or paste").tap();
  const editor = page.getByLabel(/Review one line/);
  await editor.fill("mobile");
  assert.ok(await editor.evaluate(el => el === document.activeElement));
  await page.setViewportSize({ width: 360, height: 410 });
  const send = button(page, "Send without Enter");
  await page.waitForFunction(() => document.querySelector("dialog")!.offsetHeight === 410);
  assert.ok(await send.evaluate(el => el.getBoundingClientRect().bottom <= 410));
  assert.ok(await page.locator("dialog").evaluate(el => el.scrollWidth === el.clientWidth));
  await send.tap();
  await button(page, "Enter").tap();
  await output(page, /Read mobile/).waitFor();
  await page.setViewportSize({ width: 420, height: 800 });
  await page.waitForFunction(() => document.querySelector("dialog")!.offsetHeight === 800);
  await button(page, "Keyboard").tap();
  await page.keyboard.type("size");
  await page.keyboard.press("Enter");
  await output(page, /Read size/).waitFor();
  const [cols, rows] = (await page.getByText(/^\d+ × \d+$/).innerText()).split(" × ");
  assert.ok((await page.locator(".xterm-rows").innerText()).includes(`Read size (${rows} ${cols})`));
}

await test("Watch, message, and hand over an isolated Pi session", { timeout: 120000 }, async t => {
  const box = fixture({ attachLease: "2s" });
  box.build();
  script(box);
  let daemon = await box.start();
  t.after(async () => { await daemon.stop(); box.clean(); });
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const page = await browser.newPage({ colorScheme: "light", permissions: ["clipboard-read", "clipboard-write"] });
  const phone = await browser.newPage({
    viewport: { width: 360, height: 720 }, isMobile: true, hasTouch: true, colorScheme: "dark",
  });
  const errors = monitor(page, phone);
  const input: Buffer[] = [];
  page.on("websocket", socket => socket.on("framesent", ({ payload }) => {
    if (Buffer.isBuffer(payload)) input.push(payload);
  }));
  const chunks: string[] = [];
  page.on("request", req => { if (req.url().includes("/assets/terminal-")) chunks.push(req.url()); });
  box.cli("ticket", "create", "--title", "Control example", "--repo", "sample", "--assign", "--status", "open");
  await page.goto(daemon.origin + "/?view=watch");
  await page.getByRole("link", { name: /#1 · stalled/ }).click();
  await button(page, "Take control").waitFor();
  const url = page.url();
  const agent = new URL(url).searchParams.get("agent")!;

  await phone.goto(url);
  await phone.bringToFront();
  await button(phone, "Take control").waitFor();
  assert.equal(chunks.length, 0);
  await compete(page, phone);
  await keyboard(page);
  // A cursor position reply can disappear again when the PTY echoes it.
  assert.equal(Buffer.concat(input).toString(), "test\rnext\r");
  assert.ok(chunks.some(chunk => chunk.endsWith(".js")));
  await phone.getByText("Another browser tab · in control").waitFor();
  assert.equal(await button(phone, "Take control").count(), 0);
  await button(phone, "Message").tap();
  await phone.getByLabel("Send message").fill("queued while attached");
  await button(phone, "Send message").tap();
  await phone.getByText("Message queued for " + agent).waitFor();
  await phone.getByRole("link", { name: "Workers", exact: true }).tap();
  await button(page, "Detach and hand back").click();
  await returned(page).waitFor();

  await phone.goto(url);
  await phone.bringToFront();
  await button(phone, "Take control").tap();
  await mobile(phone);
  await phone.context().setOffline(true);
  await phone.getByText(/Disconnected. Input/).waitFor();
  await phone.context().setOffline(false);
  await button(phone, "Reconnect").tap();
  await control(phone).waitFor();
  box.cli("detach", agent);
  await returned(phone).waitFor();
  await button(page, "Reconnect").click();
  await control(page).waitFor();
  await phone.getByText("Another browser tab · in control").waitFor();
  await daemon.stop();
  await page.getByText(/Daemon stopping|Connection lost/).waitFor();
  daemon = await box.start(false, new URL(daemon.origin).port);
  assert.match(box.cli("status"), /attached/);
  await button(phone, "Reconnect").tap();
  await control(phone).waitFor();
  const count = input.length;
  await page.keyboard.type("expired");
  await button(phone, "Keyboard").tap();
  await phone.keyboard.type("fresh");
  await phone.keyboard.press("Enter");
  await output(phone, /Read fresh/).waitFor();
  assert.equal(input.length, count);
  assert.equal(await page.locator("dialog").count(), 0);
  await page.getByText("Another browser tab · in control").waitFor();
  await phone.close();
  await button(page, "Reconnect").waitFor();
  assert.match(box.cli("status"), /Control example/);
  await pending(page, box, daemon.origin);
  await delayedHandBack(page);
  assert.deepEqual(errors, []);
});

async function pending(page: Page, box: ReturnType<typeof fixture>, origin: string) {
  box.cli("ticket", "create", "--title", "Busy worker", "--repo", "sample", "--assign", "--status", "open", "--model", "fixture/hold");
  await page.goto(origin + "/?view=watch");
  await page.getByRole("link", { name: /#2 · working/ }).click();
  await button(page, "Take control").click();
  await page.getByText("Waiting for the turn to finish…").waitFor();
  assert.equal(await button(page, "Keyboard").count(), 0);
  await button(page, "Cancel").click();
  await page.getByText("Attachment cancelled.").waitFor();
  assert.match(box.cli("status"), /Busy worker.*working/);
  box.cli("ticket", "cancel", "2");
}

async function compete(page: Page, phone: Page) {
  // Hold the phone's valid offer until the other tab has acquired the lease.
  await phone.route("**/GetTerminal", async route => {
    if (!route.request().postDataJSON().prepare) return route.continue();
    const response = await route.fetch();
    assert.ok((await response.json()).protocol);
    await page.evaluate(() => navigator.clipboard.writeText("unchanged"));
    await button(page, "Take control").press("Enter");
    await control(page).waitFor();
    await route.fulfill({ response });
  });
  await button(phone, "Take control").tap();
  await phone.getByText(/Control unavailable/).waitFor();
  await phone.unroute("**/GetTerminal");
}

function monitor(page: Page, phone: Page) {
  const errors: string[] = [];
  for (const tab of [page, phone]) {
    tab.setDefaultTimeout(10000);
    tab.on("pageerror", e => errors.push(e.message));
    tab.on("console", msg => { if (msg.text().includes("Content Security Policy")) errors.push(msg.text()); });
  }
  return errors;
}

async function delayedHandBack(page: Page) {
  const sent: (string | Buffer)[] = [];
  await page.route("**/GetTerminal", route => route.fulfill({ json: {
    state: "working", mode: "join", protocol: route.request().postDataJSON().prepare ? "scripted" : "",
  } }));
  await page.routeWebSocket("**/terminal/*", socket => {
    socket.onMessage(data => sent.push(data));
    socket.send(JSON.stringify({ state: "attaching" }));
    socket.send(JSON.stringify({ state: "attached" }));
  });
  await page.reload();
  await button(page, "Join live").click();
  await button(page, "Keyboard").click();
  await page.keyboard.press("Escape");
  await button(page, "Detach and hand back").click();
  await page.getByText("Returning control…").waitFor();
  await page.keyboard.type("ignored");
  await button(page, "Close without confirmation").press("Enter");
  await page.getByText(/Hand-back unconfirmed/).waitFor();
  assert.deepEqual(sent.filter(data => Buffer.isBuffer(data)), [Buffer.from("\x1b")]);
  assert.equal(sent.at(-1), "detach");
}
