import { audio, decisionSpeech, globalSpeech } from "./speech.ts";
import { DatabaseSync } from "node:sqlite";
import { questions } from "./attention.ts";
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

async function inspectReply(phone: Page, id: string) {
  const suggestion = phone.locator('article[data-kind="assistant"]');
  await suggestion.getByText("Assistant suggestion").waitFor();
  assert.match(await suggestion.innerText(), new RegExp("Discuss question #" + id + " on ticket #1"));
  assert.match(await suggestion.innerText(), /Which colour\?/);
  assert.doesNotMatch(await suggestion.innerText(), /Which size/);
  await message(phone).fill("follow up");
  async function visit(label: string, heading: string) {
    await link(phone, "#1 " + label).tap();
    await phone.getByRole("complementary").getByRole("heading", { name: heading, exact: true }).waitFor();
    assert.equal(await phone.getByRole("main").count(), 0);
    await phone.goBack();
    assert.equal(await message(phone).inputValue(), "follow up");
  }
  await visit("Reviews", "Pull requests · 0");
  await visit("Progress", "Progress");
  await visit("Ticket", "Ticket #1");
  assert.equal(await suggestion.getByRole("link").count(), 3);
  assert.ok(await phone.locator("main .scroll").evaluate(el => el.scrollWidth <= el.clientWidth));
}

async function discussNew(phone: Page, id: string) {
  const card = phone.locator("section").filter({ hasText: "Which colour?" });
  await card.getByLabel("Send answer").fill("My draft");
  await card.getByRole("button", { name: "Discuss with orchestrator" }).tap();
  await link(phone, "New ticket chat").tap();
  assert.equal(await phone.getByLabel("Ticket ID").isEditable(), false);
  await button(phone, "Create conversation").tap();
  await phone.locator('[data-status="Live"]').waitFor();
  await send(phone, "Consider [see](ticket:1) [here](status:1) [approve](review:1) [bad](ticket:1?view=settings) [bad](javascript:alert) safely");
  await inspectReply(phone, id);
  await link(phone, "Review answer #" + id).tap();
  await phone.getByRole("heading", { name: "Your decision" }).waitFor();
  assert.equal(await phone.getByLabel("Send answer").inputValue(), "My draft");
  await phone.goBack();
  await message(phone).waitFor();
  await phone.goForward();
  await phone.getByLabel("Send answer").fill("Blue");
}

await test("discuss one ask, confirm separately and reject a competing answer in an existing chat", { timeout: 120000 }, async t => {
  const box = fixture();
  box.build();
  const daemon = await box.start();
  t.after(async () => { await daemon.stop(); box.clean(); });
  box.cli("ticket", "create", "--title", "Choose palette", "--repo", "sample", "--assign", "--status", "open", "--model", "fixture/hold");
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const desktop = await browser.newPage({ colorScheme: "light" });
  const phone = await browser.newPage({ colorScheme: "dark", isMobile: true, hasTouch: true, viewport: { width: 320, height: 680 } });
  phone.setDefaultTimeout(10000);
  desktop.setDefaultTimeout(10000);
  await desktop.goto(daemon.origin + "/?view=agents");
  await desktop.getByText("working", { exact: true }).waitFor();
  const db = new DatabaseSync(join(box.env.XDG_STATE_HOME, "slop-bot", "state.db"));
  t.after(() => db.close());
  const { ask } = questions(db);
  const colour = String(ask("Which colour?"));
  const size = String(ask("Which size?"));
  const answers = () => db.prepare("SELECT body FROM messages WHERE kind='answer' ORDER BY id").all().map(row => row.body);
  await phone.goto(daemon.origin);
  await link(phone, "Needs attention · 2").tap();
  await discussNew(phone, colour);
  assert.deepEqual(answers(), []);
  await button(phone, "Send answer").tap();
  await phone.getByText(/Answer queued for/).waitFor();
  await phone.getByText(/no longer available/).waitFor();
  await link(phone, "Back to attention").tap();
  await phone.getByText("Which size?", { exact: true }).waitFor();
  assert.equal(await phone.evaluate(() => document.activeElement?.id), "ask-" + size);
  assert.equal(await phone.getByLabel("Send answer").count(), 1);
  assert.equal(answers().length, 1);
  assert.match(String(answers()[0]), /Blue$/);
  await desktop.goto(daemon.origin + "/?view=work&ticket=1");
  await link(desktop, "Review question #" + size).press("Enter");
  await button(desktop, "Discuss with orchestrator").press("Enter");
  await desktop.getByRole("link", { name: /Ticket #1/ }).press("Enter");
  await desktop.locator('[data-status="Live"]').waitFor();
  await send(desktop, "Any advice?");
  await desktop.locator('article[data-kind="assistant"]').filter({ hasText: "Discuss question #" + size }).waitFor();
  await phone.getByLabel("Send answer").fill("Small");
  await button(phone, "Send answer").tap();
  await phone.getByText("You’re all caught up").waitFor();
  await link(desktop, "Review answer #" + size).press("Enter");
  await desktop.getByText(/no longer available/).waitFor();
  assert.equal(await desktop.getByLabel("Send answer").count(), 0);
  assert.equal(answers().length, 2);
  assert.match(String(answers()[1]), /Small$/);
  box.cli("ticket", "cancel", "1");
});

await test("speech stays local until explicit confirmation and drops stale recognition", { timeout: 120000 }, async t => {
  const box = fixture();
  box.build();
  const daemon = await box.start();
  t.after(async () => { await daemon.stop(); box.clean(); });
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const desktop = await browser.newPage({ colorScheme: "light" });
  const phone = await browser.newPage({ colorScheme: "dark", isMobile: true, hasTouch: true, viewport: { width: 320, height: 680 } });
  desktop.setDefaultTimeout(10000);
  phone.setDefaultTimeout(10000);
  const desktopAudio = await audio(desktop);
  const phoneAudio = await audio(phone);
  await desktop.goto(daemon.origin);
  await button(desktop, "Create conversation").click();
  await globalSpeech(desktop, desktopAudio);
  box.cli("ticket", "create", "--title", "Choose palette", "--repo", "sample", "--assign", "--status", "open", "--model", "fixture/hold");
  await link(desktop, "Agents").click();
  await desktop.getByText("working", { exact: true }).waitFor();
  const db = new DatabaseSync(join(box.env.XDG_STATE_HOME, "slop-bot", "state.db"));
  t.after(() => db.close());
  const { ask } = questions(db);
  const id = String(ask("Which colour?"));
  const second = String(ask("Which size?"));
  const answers = () => db.prepare("SELECT body FROM messages WHERE kind='answer' ORDER BY id").all().map(row => row.body);
  await phone.goto(daemon.origin + "/?view=chat&ask=" + id + "&subject=1&panel=new");
  await button(phone, "Create conversation").tap();
  await phoneAudio.open();
  await phoneAudio.listen();
  await phoneAudio.say("status");
  await phoneAudio.spoken(/ticket 1 chat/);
  await link(phone, "Review answer #" + id).tap();
  await phoneAudio.end();
  await decisionSpeech(phone, phoneAudio, id);
  assert.deepEqual(answers(), []);
  await button(phone, "Confirm answer").tap();
  await phone.getByText(/Answer queued for/).waitFor();
  assert.equal(answers().length, 1);
  assert.match(String(answers()[0]), /Blue$/);
  await phone.goto(daemon.origin + "/?view=chat&chat=2&ask=" + second + "&subject=1&panel=answer");
  await phoneAudio.open();
  await phoneAudio.listen();
  await phoneAudio.say("answer Small");
  await phoneAudio.spoken(/question .*Small/);
  await desktop.goto(daemon.origin + "/?view=attention");
  await desktop.getByLabel("Send answer").fill("Large");
  await button(desktop, "Send answer").click();
  await phone.getByText(/no longer available/).waitFor();
  await phoneAudio.end();
  assert.equal(await button(phone, "Confirm answer").count(), 0);
  assert.equal(answers().length, 2);
  assert.match(String(answers()[1]), /Large$/);
  box.cli("ticket", "cancel", "1");
});
