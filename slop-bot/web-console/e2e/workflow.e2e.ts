import assert from "node:assert/strict";
import { chromium } from "playwright";
import { scenario, stepTimeout } from "./fixture.ts";

// trial opts into the team workflow while the global default is off. The
// form says which default a new ticket gets as its primary repository
// changes, and the ticket is filed as it said.
await scenario("the ticket form shows and files the primary repository's team workflow default", async (t, box) => {
  const daemon = await box.start();
  t.after(daemon.stop);
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const page = await browser.newPage();
  page.setDefaultTimeout(stepTimeout);
  await page.goto(daemon.origin + "/manage/?view=settings");
  await page.getByRole("heading", { name: "Repository defaults" }).waitFor();
  await page.getByText("Repo trial", { exact: true }).waitFor();

  async function file(title: string, repos: string[], shown: string) {
    await page.getByRole("link", { name: "Work", exact: true }).click();
    await page.getByRole("button", { name: "New ticket", exact: true }).click();
    await page.getByLabel("Title", { exact: true }).fill(title);
    for (const repo of repos) await page.getByLabel(repo, { exact: true }).check(); // oxlint-disable-line no-await-in-loop -- the first ticked is primary
    const choice = page.getByRole("combobox", { name: /Team workflow/ });
    assert.equal(await choice.locator("option:checked").innerText(), shown);
    const created = page.waitForResponse(r => r.url().endsWith("/CreateTicket"));
    await page.getByRole("button", { name: "Create ticket", exact: true }).click();
    const { id } = await (await created).json() as { id: string };
    await page.getByRole("complementary").getByRole("heading", { name: title }).waitFor();
    return id;
  }
  const none = await file("No repository", [], "Default: Out · workflow.enabled, not set");
  const inTrial = await file("Trial first", ["trial", "sample"], "Default: In · repo trial's own default");
  const inSample = await file("Sample first", ["sample", "trial"], "Default: Out · workflow.enabled, not set");

  assert.doesNotMatch(box.cli("ticket", "show", none), /workflow:/);
  assert.match(box.cli("ticket", "show", inTrial), /- workflow: epic\/lead_intake/);
  assert.doesNotMatch(box.cli("ticket", "show", inSample), /workflow:/);
}, { trial: true });
