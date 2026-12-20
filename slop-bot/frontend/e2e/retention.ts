import assert from "node:assert/strict";
import type { Page } from "playwright";
import type { fixture } from "./fixture.ts";

export async function retention(page: Page, box: ReturnType<typeof fixture>, cancel: boolean) {
  const title = cancel ? "Keep this local example" : "Remove this local example";
  const { id } = JSON.parse(box.cli("ticket", "create", "--json", "--title", title));
  box.cli("ticket", "cancel", String(id));
  await page.goto(new URL("/?view=settings", page.url()).href);
  const section = page.getByRole("region", { name: "Local data retention" });
  const button = (name: string) => section.getByRole("button", { name, exact: true });
  if (cancel) {
    await button("Preview retention").click();
    await section.getByText(/Automatic cleanup is off/).waitFor();
    await button("Review automatic cleanup").click();
    await section.getByRole("alert").filter({ hasText: "permanently deletes" }).waitFor();
    await button("Cancel").click();
    await button("Preview retention").click();
    await section.getByText(/Automatic cleanup is off/).waitFor();
    await button("Review automatic cleanup").click();
    await button("Enable automatic cleanup").click();
    await section.getByText("Automatic cleanup enabled.").waitFor();
    await button("Preview retention").click();
    await section.getByText(/Automatic cleanup is on/).waitFor();
    await button("Review pause").click();
    await button("Pause automatic cleanup").click();
    await section.getByText("Automatic cleanup paused.").waitFor();
  }
  await section.getByLabel("Preview scope").selectOption("ticket");
  await section.getByLabel("Ticket ID").fill(String(id));
  await button("Preview retention").press("Enter");
  await section.getByText("Ticket #" + id, { exact: true }).waitFor();
  await button("Review deletion").press("Enter");
  assert.equal(await button("Delete permanently").isDisabled(), true);
  assert.equal(await section.evaluate(el => el.scrollWidth <= el.clientWidth), true);
  assert.ok(box.cli("ticket", "show", String(id)).includes(title));
  if (cancel) {
    await button("Cancel").press("Enter");
    assert.ok(box.cli("ticket", "show", String(id)).includes(title));
    assert.equal(await button("Preview retention").evaluate(el => el === document.activeElement), true);
    return;
  }
  await section.getByRole("checkbox", { name: /irreversible/ }).check();
  await button("Delete permanently").click();
  await section.getByText("Local records deleted.").waitFor();
  await button("Preview retention").click();
  await section.getByText("No matching records can be deleted.").waitFor();
}
