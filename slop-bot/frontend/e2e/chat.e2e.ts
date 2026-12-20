import assert from "node:assert/strict";
import { readdirSync, unlinkSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import { chromium, type Page } from "playwright";
import { fixture } from "./fixture.ts";

const button = (page: Page, name: string) => page.getByRole("button", { name, exact: true });
const message = (page: Page) => page.getByRole("textbox", { name: "Message", exact: true });
const link = (page: Page, name: string) => page.getByRole("link", { name, exact: true });

async function send(page: Page, text: string) {
  await message(page).fill(text);
  await message(page).press("Enter");
}

async function create(page: Page, scope: string, model: string) {
  await link(page, "New chat").click();
  await page.getByLabel("Scope").selectOption(scope);
  if (scope === "repository") await page.getByRole("combobox", { name: "Repository" }).selectOption("sample");
  if (scope === "ticket") {
    await page.getByLabel("Ticket ID").fill("1");
    await page.getByRole("combobox", { name: "Mode" }).selectOption("management");
  }
  await page.getByLabel("Model", { exact: true }).fill(model);
  await page.getByLabel("Effort").selectOption("low");
  await button(page, "Create conversation").click();
  await message(page).waitFor();
}

async function scrollback(page: Page) {
  await create(page, "repository", "fixture/scroll");
  await send(page, "repository prompt");
  await page.getByText(/echo:repository prompt/).waitFor();
  const viewport = page.getByRole("region", { name: "Transcript" });
  await button(page, "Load older").click();
  await page.getByText(/step-08$/).waitFor();
  await viewport.evaluate(node => { node.scrollTop = 120; });
  await message(page).fill("repository draft");
  await link(page, "Dashboard").click();
  await link(page, "Conversations").click();
  await page.getByText(/step-08$/).waitFor();
  assert.equal(await viewport.evaluate(node => node.scrollTop), 120);
  assert.equal(await message(page).inputValue(), "repository draft");
  await button(page, "Jump to latest").click();
  await page.getByText(/echo:repository prompt/).waitFor();
  assert.equal(await page.getByText(/global prompt/).count(), 0);
}

async function manage(page: Page) {
  await page.locator(".chat-context summary").click();
  await page.getByLabel("Conversation title").fill("Build notes");
  await button(page, "Rename").click();
  await page.locator("summary").getByText("Build notes").waitFor();
  await button(page, "Pin").click();
  await button(page, "Unpin").waitFor();
  await button(page, "Archive").click();
  await button(page, "Unarchive").waitFor();
  await link(page, "Chat history").click();
  await button(page, "Archived").click();
  await button(page, "Pinned only").click();
  await page.getByRole("searchbox").fill("repository prompt");
  await page.getByRole("link", { name: /Build notes/ }).click();
  await page.locator(".chat-context summary").click();
  await button(page, "Unarchive").click();
  assert.equal(await message(page).inputValue(), "repository draft");
}

async function concurrent(page: Page, phone: Page) {
  await create(phone, "ticket", "fixture/hold");
  await phone.locator("summary").filter({ hasText: "management" }).waitFor();
  await send(phone, "ticket prompt");
  await button(phone, "Stop").waitFor();
  await send(phone, "do this next");
  await phone.getByText(/1\/\d+ queued/).waitFor();
  await message(phone).fill("ticket draft");
  await phone.getByRole("link", { name: /#1 Details/ }).tap();
  await phone.getByRole("complementary").waitFor();
  assert.equal(await phone.getByRole("main").count(), 0);
  await button(phone, "Back to work").tap();
  assert.equal(await message(phone).inputValue(), "ticket draft");
  assert.equal(await phone.locator("main .scroll").evaluate(el => el.scrollWidth <= el.clientWidth), true);
  // Global and ticket orchestration both run while the ticket turn is held.
  await link(page, "Chat history").click();
  await page.getByRole("link", { name: /Global chat/ }).click();
  let release!: () => void;
  const held = new Promise<void>(resolve => { release = resolve; });
  await page.route("**/SendPrompt", async route => {
    const response = await route.fetch();
    await held;
    await route.fulfill({ response });
  }, { times: 1 });
  await send(page, "parallel request");
  await page.getByText(/echo:parallel request/).waitFor();
  assert.equal(await phone.getByText(/parallel request/).count(), 0);
  await phone.context().setOffline(true);
  await phone.locator('[data-status="Offline"]').waitFor();
  await link(page, "Chat history").click();
  await page.getByRole("link", { name: /Ticket #1/ }).click();
  await message(page).fill("desktop draft");
  const receipt = page.waitForResponse("**/SendPrompt");
  release();
  assert.equal((await receipt).status(), 200);
  await button(page, "Stop").click();
  await page.getByText(/Turn cancelled/).waitFor();
  assert.equal(await message(page).inputValue(), "desktop draft");
  assert.equal(await page.getByText(/parallel request/).count(), 0);
  await phone.context().setOffline(false);
  await phone.getByText(/Turn cancelled/).waitFor();
  assert.equal(await message(phone).inputValue(), "ticket draft");
  assert.equal(await phone.getByText("do this next", { exact: true }).count(), 1);
}

async function expire(page: Page, home: string) {
  const dir = join(home, "workspace");
  const files = readdirSync(dir).filter(name => name.startsWith(".fake-pi-session-"));
  assert.equal(files.length, 1);
  unlinkSync(join(dir, files[0]));
  await send(page, "resume");
  await page.getByText(/Native session unavailable/).waitFor();
  await send(page, "fresh request");
  assert.equal(await message(page).inputValue(), "fresh request");
  await button(page, "Continue").click();
  await page.getByText(/Continuing in a new native session/).waitFor();
  await page.getByText(/echo:Saved conversation excerpt/).waitFor();
}

await test("isolated orchestration survives busy workers, scope changes, provider loss and disconnected tabs", { timeout: 120000 }, async t => {
  const box = fixture();
  box.build();
  const daemon = await box.start();
  t.after(async () => { await daemon.stop(); box.clean(); });
  box.cli("concurrency", "set", "max_active=1");
  box.cli("ticket", "create", "--title", "Busy worker", "--repo", "sample", "--assign", "--status", "open", "--model", "fixture/hold");
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const desktop = await browser.newPage({ colorScheme: "light" });
  const phone = await browser.newPage({ colorScheme: "dark", isMobile: true, hasTouch: true, viewport: { width: 360, height: 720 } });
  const errors: Error[] = [];
  for (const page of [desktop, phone]) {
    page.setDefaultTimeout(8000);
    page.on("pageerror", error => errors.push(error));
  }
  await desktop.goto(daemon.origin);
  await button(desktop, "Create conversation").click();
  await desktop.waitForFunction(async () => {
    const result = await fetch("/api/slopbot.web.v1.WebService/GetDashboard", {
      method: "POST", headers: { "Connect-Protocol-Version": "1", "Content-Type": "application/json" }, body: "{}",
    });
    return (await result.json()).agents?.[0]?.state === "working";
  });
  assert.match(box.cli("status"), /pool 1\/1/);
  await send(desktop, "global prompt");
  await desktop.getByText(/echo:global prompt/).waitFor();
  assert.match(box.cli("status"), /pool 1\/1/);
  box.cli("ticket", "cancel", "1");
  await link(desktop, "Agents").getByText("0").waitFor();
  await phone.goto(daemon.origin);
  await phone.getByText(/echo:global prompt/).waitFor();
  await expire(desktop, box.home);
  await scrollback(desktop);
  await manage(desktop);
  await concurrent(desktop, phone);
  await create(desktop, "repository", "fixture/fail");
  await send(desktop, "bad model");
  await desktop.getByText(/Turn failed/).waitFor();
  assert.equal(await desktop.getByText(/ticket prompt/).count(), 0);
  assert.deepEqual(errors, []);
});
