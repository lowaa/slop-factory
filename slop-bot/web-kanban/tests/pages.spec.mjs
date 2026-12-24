import { test, expect } from "../../../dev-tools/browser/fixture.mjs";
import { mockApi, ticket } from "./helpers.mjs";

test.describe("link back to the landing page", () => {
  test("shows when the daemon has another page", async ({ page }) => {
    await mockApi([ticket()], { pages: 2 }).install(page);
    await page.goto("/");
    const link = page.getByTestId("all-pages");
    await expect(link).toBeVisible();
    await expect(link).toHaveAttribute("href", "/");
  });

  for (const [name, refused] of [["the kanban is the only page", false], ["the daemon doesn't say", true]]) {
    test(`stays hidden when ${name}`, async ({ page }) => {
      const api = mockApi([ticket()]);
      if (refused) api.refuse("ListPages", { code: "unavailable", message: "not now" });
      await api.install(page);
      await page.goto("/");
      await expect(page.locator(".app-header")).toHaveAttribute("data-other-pages", "false");
      await expect(page.getByTestId("all-pages")).toBeHidden();
    });
  }
});
