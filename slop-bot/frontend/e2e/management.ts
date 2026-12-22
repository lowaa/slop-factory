import assert from "node:assert/strict";
import type { Page } from "playwright";
import type { fixture } from "./fixture.ts";

type Box = ReturnType<typeof fixture>;
const button = (page: Page, name: string) => page.getByRole("button", { name, exact: true });

export async function createAndRetry(page: Page, box: Box) {
  await page.getByRole("link", { name: "Work", exact: true }).click();
  await button(page, "New ticket").press("Enter");
  await page.keyboard.press("Tab");
  assert.equal(await page.getByLabel("Title", { exact: true }).evaluate(el => el === document.activeElement), true);
  await page.getByLabel("Title", { exact: true }).fill("Prepare handout");
  await page.getByLabel("Description").fill("Review with editors");
  await page.getByLabel("sample", { exact: true }).check();
  await page.getByLabel("Blocker IDs").fill("1");
  await page.getByLabel("Allow auto-merge after checks").check();
  await page.getByLabel("Background work").check();
  await page.getByLabel(/^Needs/).fill("gpu");
  await page.getByRole("combobox", { name: "Harness" }).selectOption("pi");
  let id = "";
  await page.route("**/CreateTicket", async route => {
    const response = await route.fetch();
    assert.equal(response.status(), 200);
    id = (await response.json()).id;
    await route.abort();
  }, { times: 1 });
  await button(page, "Create ticket").click();
  await button(page, "Retry submission").click();
  const pane = page.getByRole("complementary");
  await pane.getByRole("heading", { name: "Prepare handout" }).waitFor();
  await pane.getByText("Blocked by", { exact: true }).waitFor();
  assert.ok(id);
  assert.equal((box.cli("ticket", "list", "--status", "preparing").match(/Prepare handout/g) ?? []).length, 1);
  assert.match(box.cli("ticket", "show", id), /Review with editors/);
  assert.match(box.cli("ticket", "show", id), /needs: gpu/);
  await pane.getByText(/Won’t start here: needs gpu/).waitFor();
  await button(page, "Edit ticket").click();
  await pane.getByLabel("Title").fill("Conflicting change");
  const model = "synthetic-model-" + "x".repeat(44);
  box.cli("ticket", "set", id, "--title", "Updated by CLI", "--model", model);
  await pane.getByText(/Changed elsewhere/).waitFor();
  assert.equal(await button(page, "Save changes").isDisabled(), true);
  assert.equal(await pane.getByLabel("Title").inputValue(), "Conflicting change");
  await button(page, "Discard").click();
  await button(page, "Edit ticket").click();
  await pane.getByLabel("Title").fill("Updated in browser");
  await pane.getByLabel(/^Needs/).fill("");
  assert.equal(await pane.getByLabel("Model").isDisabled(), true);
  assert.equal(await pane.getByRole("combobox", { name: "Effort" }).isDisabled(), true);
  await button(page, "Save changes").click();
  await pane.getByRole("heading", { name: "Updated in browser" }).waitFor();
  assert.match(box.cli("ticket", "show", id), /Updated in browser/);
  assert.doesNotMatch(box.cli("ticket", "show", id), /needs:/);
  assert.ok(box.cli("ticket", "show", id).includes(model));
  return id;
}

export async function phoneComment(page: Page, box: Box, id: string) {
  await page.getByRole("link", { name: "Open navigation" }).click();
  await page.getByRole("link", { name: "Work", exact: true }).click();
  await page.getByRole("link", { name: /Updated in browser/ }).click();
  await button(page, "Add comment").click();
  const pane = page.getByRole("complementary");
  await pane.getByLabel("Comment").fill("Ready to share");
  assert.equal(await pane.evaluate(el => el.scrollWidth <= el.clientWidth), true);
  await button(page, "Back to work").click();
  await page.getByRole("link", { name: /Updated in browser/ }).click();
  await button(page, "Add comment").click();
  assert.equal(await pane.getByLabel("Comment").inputValue(), "Ready to share");
  await button(page, "Post comment").click();
  // The open draft holds the same text until the comment is stored.
  await pane.getByRole("paragraph").filter({ hasText: /^Ready to share$/ }).waitFor();
  assert.match(box.cli("ticket", "show", id), /Ready to share/);
}
