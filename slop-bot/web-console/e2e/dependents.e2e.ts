import assert from "node:assert/strict";
import { chromium, type Page } from "playwright";
import { scenario, stepTimeout, type Fixture } from "./fixture.ts";

const button = (page: Page, name: string) => page.getByRole("button", { name, exact: true });

function file(box: Fixture, title: string, ...on: string[]): string {
  const blockers = on.flatMap(id => ["--blocked-on", id]);
  return JSON.parse(box.cli("ticket", "create", "--title", title, ...blockers, "--json")).id;
}

function ticket(box: Fixture, id: string): { status: string; blockers: string[] } {
  const { status, blocked_by: blockedBy = [] } = JSON.parse(box.cli("ticket", "show", id, "--json"));
  return { status, blockers: blockedBy.map((b: { id: string }) => b.id) };
}

async function cancelInConsole(page: Page, origin: string, id: string) {
  await page.goto(`${origin}/manage/?view=work&ticket=${id}`);
  await button(page, "Edit ticket").click();
  const pane = page.getByRole("complementary");
  await pane.getByRole("combobox", { name: "Status" }).selectOption("cancelled");
  return pane;
}

// The console asks as the status is chosen; what is left waiting is under
// Needs attention until it is settled there.
async function inTheConsole(page: Page, origin: string, box: Fixture) {
  const before = file(box, "Console prerequisite");
  const instead = file(box, "Console replacement");
  const waiting = file(box, "Console dependent", before);
  const pane = await cancelInConsole(page, origin, before);
  const choice = pane.getByLabel("What the waiting tickets do");
  await button(page, "Save changes").click();
  assert.equal(await choice.evaluate((el: HTMLSelectElement) => el.validity.valueMissing), true);
  assert.notEqual(ticket(box, before).status, "cancelled");

  // One that begins to wait meanwhile is shown before it is decided for.
  const late = file(box, "Console latecomer", before);
  await pane.getByRole("link", { name: "#" + late, exact: true }).waitFor();
  await choice.selectOption("keep_blocked");
  await button(page, "Save changes").click();
  await pane.locator("strong").filter({ hasText: /^cancelled$/ }).waitFor();
  assert.deepEqual(ticket(box, waiting).blockers, [before]);

  await page.goto(origin + "/manage/?view=attention");
  const item = page.locator("section").filter({ has: page.getByRole("heading", { name: "Cancelled, but still waited on" }) });
  await item.getByText("Console prerequisite").waitFor();
  await item.getByRole("button", { name: "Settle" }).click();
  await item.getByLabel("What the waiting tickets do").selectOption("replace");
  await item.getByLabel("Replacement ID").fill(waiting);
  await item.getByRole("button", { name: "Apply" }).click();
  await item.getByRole("alert").filter({ hasText: "cycle" }).waitFor();
  assert.deepEqual(ticket(box, late).blockers, [before]);
  await item.getByLabel("Replacement ID").fill(instead);
  await item.getByRole("button", { name: "Apply" }).click();
  await item.waitFor({ state: "detached" });
  assert.deepEqual(ticket(box, waiting).blockers, [instead]);
  assert.deepEqual(ticket(box, late).blockers, [instead]);
}

async function onTheKanban(page: Page, origin: string, box: Fixture) {
  const before = file(box, "Kanban prerequisite");
  const other = file(box, "Kanban other");
  const waiting = file(box, "Kanban dependent", before, other);
  await page.goto(origin + "/kanban/");
  await page.getByText("Kanban prerequisite").first().click();
  await page.getByTestId("ticket-edit").click();
  const dialog = page.getByTestId("edit-ticket-dialog");
  await dialog.getByTestId("form-status").selectOption("cancelled");
  await dialog.getByTestId("form-submit").click();
  const asked = dialog.getByTestId("form-dependents");
  await asked.getByText(`#${waiting} Kanban dependent`).waitFor();
  assert.notEqual(ticket(box, before).status, "cancelled");
  await asked.getByTestId("form-dependents-unblock").check();
  await dialog.getByTestId("form-submit").click();
  await dialog.waitFor({ state: "detached" });
  assert.equal(ticket(box, before).status, "cancelled");
  assert.deepEqual(ticket(box, waiting).blockers, [other]);
}

function cancels(workflow: boolean) {
  return scenario(`cancelling a prerequisite asks what waits on it, workflow ${workflow ? "on" : "off"}`, async (t, box) => {
    const daemon = await box.start();
    t.after(daemon.stop);
    const browser = await chromium.launch();
    t.after(() => browser.close());
    const page = await browser.newPage();
    page.setDefaultTimeout(stepTimeout);
    await inTheConsole(page, daemon.origin, box);
    await onTheKanban(page, daemon.origin, box);
  }, { workflow });
}

await cancels(false);
await cancels(true);
