import assert from "node:assert/strict";
import { appendFileSync, mkdirSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import { chromium, type Page } from "playwright";
import { fixture, workerStatus } from "./fixture.ts";

type Box = ReturnType<typeof fixture>;
const button = (page: Page, name: string) => page.getByRole("button", { name, exact: true });

// Only the worker runs in this worktree. Exercise its real CLI identity
// through each turn without giving either orchestrator a scripted answer.
function publisher(home: string) {
  // The peer records prompts in the checkout. Let normal cleanup remove
  // those files so an untracked file doesn't hold the ticket forever.
  const info = join(home, "sample", ".git", "info");
  mkdirSync(info, { recursive: true });
  appendFileSync(join(info, "exclude"), "\n.fake-pi-session-*\n");
  const pi = join(home, "bin", "pi");
  renameSync(pi, pi + "-peer");
  writeFileSync(pi, `#!/bin/sh
set -eu
[ "\${PWD##*/}" = "t1-sample" ] || exec pi-peer "$@"
publish() {
  printf '# %s' "$1" > "$HOME/result.md"
  slop-bot artifact add --file "$HOME/result.md" --title Palette.md >/dev/null
}
while IFS= read -r line; do
  case "$line" in
    *"Use cobalt"*) slop-bot ready-to-merge >/dev/null ;;
    *"authorised to merge this ticket"*) publish Cobalt ;;
    *"Add stripes"*)
      printf '%s' "$line" > "$HOME/feedback"
      publish "Striped cobalt"
      slop-bot done --summary "Published stripes" >/dev/null ;;
    *'"type":"prompt"'*)
      if [ ! -e "$HOME/asked" ]; then slop-bot ask "Which palette?" > "$HOME/asked"; fi ;;
  esac
  printf '%s\\n' "$line"
done | pi-peer "$@"
`, { mode: 0o700 });
}

async function send(page: Page, prompt: string) {
  const message = page.getByRole("textbox", { name: "Message", exact: true });
  await message.fill(prompt);
  await message.press("Enter");
  await page.locator('article[data-kind="assistant"]').filter({ hasText: prompt }).waitFor();
}

async function layout(page: Page, name: string, selector: string) {
  assert.ok(await page.locator(selector).evaluate(el => el.scrollWidth <= el.clientWidth));
  const dir = process.env.SLOP_BOT_SCREENSHOTS;
  if (dir) await page.screenshot({ path: join(dir, name + ".png") });
}

async function discuss(page: Page) {
  await button(page, "Create conversation").press("Enter");
  await send(page, "Check palette work");
  await page.getByRole("link", { name: /Needs attention · [1-9]/ }).press("Enter");
  await page.getByText("Which palette?", { exact: true }).waitFor();
  await button(page, "Discuss with orchestrator").press("Enter");
  await page.getByRole("link", { name: "New ticket chat" }).press("Enter");
  await button(page, "Create conversation").press("Enter");
  await send(page, "Suggest cobalt");
  await page.reload();
  await page.locator('article[data-kind="assistant"]').filter({ hasText: "Which palette?" }).waitFor();
  await layout(page, "discussion", "main .scroll");
  await page.getByRole("link", { name: /Review answer #/ }).press("Enter");
  await page.getByLabel("Send answer").fill("Use cobalt");
  await button(page, "Send answer").press("Enter");
  await page.getByText(/Answer queued for/).waitFor();
  await page.getByRole("link", { name: "Back to attention" }).press("Enter");
}

async function approve(page: Page, box: Box) {
  await button(page, "Approve merge…").press("Enter");
  const confirm = button(page, "Confirm merge approval");
  await confirm.waitFor();
  assert.equal(box.cli("artifact", "list", "--ticket", "1"), "");
  const approval = page.waitForResponse("**/ApproveMerge");
  await confirm.press("Enter");
  const result = await approval;
  assert.equal(result.status(), 200);
  const { ticket, agent, waitId } = result.request().postDataJSON();
  assert.equal(ticket, "1");
  assert.ok(agent && BigInt(waitId) > 0n);
  await page.getByText(/Merge authorised for #1/).waitFor();
  return agent;
}

async function feedback(phone: Page, box: Box, agent: string) {
  await workerStatus(phone, "state", "stalled");
  await button(phone, "Results").tap();
  await phone.getByRole("button", { name: /^Palette.md · v1/ }).tap();
  await phone.getByRole("heading", { name: "Cobalt", exact: true }).waitFor();
  const [first] = JSON.parse(box.cli("artifact", "list", "--ticket", "1", "--json"));
  assert.equal(first.agent, agent);
  await button(phone, "Give feedback").tap();
  await phone.getByLabel("Worker message").fill("Add stripes");
  await button(phone, "Send to worker").tap();
  await phone.getByText("Accepted for " + agent + " · staged").waitFor();
  await phone.reload();
  await phone.getByText(/Published stripes/).first().waitFor();
  assert.ok(readFileSync(join(box.home, "feedback"), "utf8").includes(first.id));
  return first.id;
}

async function history(phone: Page, box: Box, id: string) {
  await phone.reload();
  await button(phone, "Results").tap();
  await phone.getByRole("button", { name: /^Palette.md · v2/ }).tap();
  await phone.getByRole("heading", { name: "Striped cobalt" }).waitFor();
  await phone.keyboard.press("Escape");
  await phone.getByRole("button", { name: /^Palette.md · v1/ }).tap();
  await phone.getByRole("heading", { name: "Cobalt", exact: true }).waitFor();
  const path = "/media/tickets/1/" + id + "/download";
  assert.equal(await phone.getByRole("link", { name: "Download" }).getAttribute("href"), path);
  box.cli("artifact", "get", id, "--output", "saved.md");
  assert.equal(readFileSync(join(box.home, "saved.md"), "utf8"), "# Cobalt");
  await layout(phone, "history", "dialog");
  return path;
}

async function cleanup(page: Page, phone: Page, path: string) {
  await page.goto(new URL("/?view=settings", page.url()).href);
  await page.getByLabel("Preview scope").selectOption("ticket");
  await page.getByLabel("Ticket ID").fill("1");
  const start = performance.now();
  await button(page, "Preview retention").press("Enter");
  const summary = await page.locator(".retention-review").innerText();
  assert.match(summary, /2 artifacts/);
  assert.match(summary, /1 conversations/);
  assert.match(summary, /1 decisions/);
  const previewMs = performance.now() - start;
  await button(page, "Review deletion").press("Enter");
  await page.getByRole("checkbox", { name: /irreversible/ }).check();
  const purge = performance.now();
  await button(page, "Delete permanently").press("Enter");
  await page.getByText("Local records deleted.").waitFor();
  console.log({ previewMs, purgeMs: performance.now() - purge });
  assert.equal(await phone.evaluate(async url => (await fetch(url)).status, path), 404);
  await phone.getByRole("dialog").waitFor({ state: "detached" });
  await page.goto(new URL("/", page.url()).href);
  await page.getByText(/echo:Check palette work/).waitFor();
}

await test("packaged CLI ticket through discussion, approval, worker feedback and history", { timeout: 120000 }, async t => {
  const box = fixture();
  let daemon: Awaited<ReturnType<Box["start"]>>;
  t.after(async () => { await daemon?.stop(); box.clean(); });
  box.build();
  publisher(box.home);
  daemon = await box.start(false, null);
  assert.equal(daemon.origin, "");
  box.cli("ticket", "create", "--title", "Choose palette", "--repo", "sample", "--status", "open");
  assert.match(box.cli("ticket", "list"), /Choose palette/);
  await daemon.stop();
  daemon = await box.start();
  assert.equal(new URL(daemon.origin).hostname, "127.0.0.1");
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const context = await browser.newContext({ viewport: { width: 1280, height: 800 }, colorScheme: "light" });
  const desktop = await context.newPage();
  const phone = await browser.newPage({ viewport: { width: 360, height: 720 }, isMobile: true, hasTouch: true, colorScheme: "dark" });
  for (const page of [desktop, phone]) page.setDefaultTimeout(10000);
  box.cli("ticket", "assign", "1");
  await desktop.goto(daemon.origin);
  await discuss(desktop);
  const other = await context.newPage();
  other.setDefaultTimeout(10000);
  await other.goto(desktop.url());
  await button(desktop, "Approve merge…").waitFor();
  const agent = await approve(other, box);
  await button(desktop, "Approve merge…").waitFor({ state: "detached" });
  await other.close();
  await phone.goto(daemon.origin + "/?view=work&ticket=1");
  const id = await feedback(phone, box, agent);
  await daemon.stop();
  daemon = await box.start(false, new URL(daemon.origin).port);
  const path = await history(phone, box, id);
  // Undelivered completion messages protect the entire group.
  box.cli("inbox");
  await cleanup(desktop, phone, path);
});
