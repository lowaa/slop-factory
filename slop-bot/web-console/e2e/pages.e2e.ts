import assert from "node:assert/strict";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { after, type TestContext } from "node:test";
import { chromium, type Page } from "playwright";
import { scenario, stepTimeout } from "./fixture.ts";

// A development build of the kanban, which isn't there until the test builds
// it: the daemon must notice without a restart.
const kanban = mkdtempSync(join(tmpdir(), "sb-kanban-"));
after(() => rmSync(kanban, { recursive: true, force: true }));

async function atConsole(page: Page) {
  await page.getByText("Connected", { exact: true }).waitFor();
  assert.equal(new URL(page.url()).pathname, "/manage/");
}

await scenario("the landing page offers what is enabled and keeps old links", async (t, box) => {
  const daemon = await box.start();
  t.after(daemon.stop);
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const desktop = await browser.newPage({ colorScheme: "light" });
  desktop.setDefaultTimeout(stepTimeout);

  // Only the console: no choice to make, and no way out to nowhere.
  await desktop.goto(daemon.origin);
  await atConsole(desktop);
  assert.equal(await desktop.getByRole("link", { name: "All pages" }).count(), 0);

  // Bookmarks and links from before the move, query and all.
  await desktop.goto(daemon.origin + "/?view=settings");
  await desktop.getByRole("heading", { name: "Settings" }).waitFor();
  assert.equal(new URL(desktop.url()).pathname + new URL(desktop.url()).search, "/manage/?view=settings");

  writeFileSync(join(kanban, "index.html"), "<!doctype html><title>Kanban</title><h1>Kanban board</h1>");
  const phone = await browser.newPage({ hasTouch: true, isMobile: true, viewport: { width: 360, height: 720 }, colorScheme: "dark" });
  phone.setDefaultTimeout(stepTimeout);
  await phone.goto(daemon.origin);
  assert.equal(new URL(phone.url()).pathname, "/");
  const choices = phone.getByRole("list", { name: "Pages" }).getByRole("link");
  await choices.first().waitFor();
  assert.deepEqual(await choices.allInnerTexts(), [
    "Console\nRun your agents and answer their questions",
    "Kanban\nSee every ticket and where it's up to",
  ]);
  await phone.getByRole("link", { name: /Kanban/ }).tap();
  await phone.getByRole("heading", { name: "Kanban board" }).waitFor();
  await phone.goBack();
  await phone.getByRole("link", { name: /Console/ }).tap();
  await atConsole(phone);
  await phone.getByRole("link", { name: "Open navigation" }).tap();
  await phone.getByRole("link", { name: "All pages" }).tap();
  await phone.getByRole("heading", { name: "Choose a page" }).waitFor();

  // A deep link still skips the choice when there is one.
  await desktop.goto(daemon.origin + "/?view=attention");
  await desktop.getByRole("heading", { name: "Attention", exact: true }).waitFor();
  await desktop.getByRole("link", { name: "All pages" }).waitFor();
}, { uiDir: kanban });

async function openBrowserPage(t: TestContext) {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const page = await browser.newPage();
  page.setDefaultTimeout(stepTimeout);
  return page;
}

await scenario("the kanban comes with the binary", async (t, box) => {
  const daemon = await box.start();
  t.after(daemon.stop);
  const ticket = box.cli("ticket", "create", "--title", "A ticket on the board");
  assert.ok(ticket);
  const page = await openBrowserPage(t);
  await page.goto(daemon.origin);
  await page.getByRole("link", { name: /Kanban/ }).click();
  // Its own scripts, and its calls to the daemon.
  await page.getByText("A ticket on the board").first().waitFor();
  assert.equal(new URL(page.url()).pathname, "/kanban/");
  await page.getByRole("link", { name: "All pages" }).click();
  await page.getByRole("heading", { name: "Choose a page" }).waitFor();
});

await scenario("a kanban that is turned off is offered nowhere", async (t, box) => {
  const daemon = await box.start();
  t.after(daemon.stop);
  const page = await openBrowserPage(t);
  await page.goto(daemon.origin);
  await atConsole(page);
  assert.equal(await page.getByRole("link", { name: "All pages" }).count(), 0);
  assert.equal((await page.goto(daemon.origin + "/kanban/"))?.status(), 404);
}, { kanban: false });
