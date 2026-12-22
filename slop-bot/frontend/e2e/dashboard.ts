import assert from "node:assert/strict";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import type { Page } from "playwright";
import type { fixture } from "./fixture.ts";

type Box = ReturnType<typeof fixture>;

export function seedWork(box: Box) {
  box.cli("ticket", "create", "--title", "Prepare notes", "--repo", "sample");
  box.cli("ticket", "create", "--title", "Publish notes", "--repo", "sample", "--blocked-on", "1");
  const db = new DatabaseSync(join(box.env.XDG_DATA_HOME, "slop-bot", "tickets.db"));
  try {
    db.exec(`
      WITH RECURSIVE ids(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM ids WHERE n < 10000)
      INSERT INTO tickets(title, status, created_at, updated_at)
      SELECT 'Archive entry ' || n, 'done', n, n FROM ids;
    `);
  } finally {
    db.close();
  }
}

export async function mobileWork(page: Page, box: Box) {
  assert.deepEqual(await page.evaluate(() => [
    window.isSecureContext, "serviceWorker" in navigator, "randomUUID" in crypto, "mediaDevices" in navigator,
  ]), [false, false, false, false]);
  await page.getByRole("link", { name: "Dashboard" }).tap();
  await page.getByText("Publish notes", { exact: true }).waitFor();
  await page.getByRole("link", { name: /Publish notes/ }).tap();
  const pane = page.getByRole("complementary");
  await pane.getByText("Blocked by").waitFor();
  assert.equal(await page.getByRole("main").count(), 0);
  assert.equal(await pane.evaluate(el => el.scrollWidth <= el.clientWidth), true);
  box.cli("ticket", "comment", "2", "Ready for review");
  await pane.getByText("Ready for review").waitFor();
  await pane.getByRole("link", { name: /Prepare notes/ }).tap();
  await pane.getByRole("heading", { name: "Prepare notes" }).waitFor();
  await page.getByRole("button", { name: "Back to work" }).tap();
  await page.getByRole("heading", { name: "Dashboard" }).waitFor();
  assert.equal(await page.locator("main .scroll").evaluate(el => el.scrollWidth <= el.clientWidth), true);
  box.cli("ticket", "set", "1", "--title", "Prepare summaries");
  await page.getByText("Prepare summaries", { exact: true }).waitFor();
  assert.equal(await page.getByRole("alert").isVisible(), true);
}

export async function desktopWork(page: Page, box: Box) {
  const sizes: number[] = [];
  page.on("request", request => {
    if (request.url().endsWith("/ListTickets")) sizes.push(request.postDataJSON().pageSize);
  });
  await page.getByRole("link", { name: "Dashboard" }).press("Enter");
  await page.getByText("Recently completed · 10").waitFor();
  const banner = page.getByRole("region", { name: "Host out of service" });
  assert.equal(await banner.count(), 0);
  box.cli("cordon");
  await banner.getByText("Host cordoned").waitFor();
  box.cli("uncordon");
  await banner.waitFor({ state: "detached" });
  assert.equal(await page.getByText(/^Archive entry /).count(), 10);
  assert.deepEqual(sizes, []);
  await page.getByRole("link", { name: "History", exact: true }).click();
  await page.getByText("Archive entry 40", { exact: true }).waitFor();
  await page.getByRole("button", { name: "Next" }).click();
  await page.getByText("Archive entry 80", { exact: true }).waitFor();
  assert.equal(await page.getByText(/^Archive entry /).count(), 40);
  assert.ok(sizes.length >= 2 && sizes.every(size => size === 40));
  await page.getByRole("link", { name: /Archive entry 80/ }).press("Enter");
  await page.getByRole("heading", { name: "Archive entry 80" }).waitFor();
  await page.keyboard.press("Escape");
  await page.getByText("Page 2", { exact: true }).waitFor();

  await page.getByRole("link", { name: "Work", exact: true }).click();
  await page.getByLabel("Repository").selectOption("sample");
  await page.getByRole("link", { name: /Publish notes/ }).press("Enter");
  await page.reload();
  await page.getByText("Blocked by", { exact: true }).waitFor();
  const session = await page.context().newCDPSession(page);
  await session.send("Page.setWebLifecycleState", { state: "frozen" });
  box.cli("ticket", "comment", "2", "Added while paused");
  await session.send("Page.setWebLifecycleState", { state: "active" });
  await page.getByText("Added while paused").waitFor();
  await page.keyboard.press("Escape");
  assert.equal(await page.getByLabel("Repository").inputValue(), "sample");

  await page.route("**/GetDashboard", route => route.abort());
  box.cli("ticket", "set", "1", "--status", "open");
  await page.getByText("Stale", { exact: true }).waitFor();
  assert.equal(await page.getByText("Prepare notes", { exact: true }).isVisible(), true);
  await page.unroute("**/GetDashboard");
  await page.getByText("Connected", { exact: true }).waitFor();
  await page.getByRole("combobox", { name: "State" }).selectOption("open");
  await page.getByText("Queue · 1 of 2").waitFor();
  box.cli("ticket", "create", "--title", "Check sample", "--repo", "sample", "--assign", "--status", "open");
  await page.getByRole("link", { name: "Agents", exact: true }).click();
  await page.getByRole("link", { name: /Check sample/ }).click();
  await page.getByText(/Worktree · sample/).waitFor();
}
