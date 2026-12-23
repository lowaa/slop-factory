import { test, expect } from "../../../dev-tools/browser/fixture.mjs";
import { mockApi, ticket } from "./helpers.mjs";

const LIST_PAGES = "**/api/slopbot.web.v1.WebService/ListPages";

function pages(...ids) {
  return { pages: ids.map((id) => ({ id, name: id, summary: id, path: `/${id}/` })) };
}

test.describe("link back to the landing page", () => {
  test("shows when the daemon has another page", async ({ page }) => {
    await mockApi([ticket()]).install(page);
    let request;
    await page.route(LIST_PAGES, async (route) => {
      request = route.request();
      await route.fulfill({ json: pages("console", "kanban") });
    });
    await page.goto("/");
    const link = page.getByTestId("all-pages");
    await expect(link).toBeVisible();
    await expect(link).toHaveAttribute("href", "/");
    expect(request.method()).toBe("POST");
    expect(request.headers()["connect-protocol-version"]).toBe("1");
  });

  for (const [name, reply] of [
    ["the kanban is the only page", { json: pages("kanban") }],
    ["the web API isn't there", { status: 404, body: "" }],
  ]) {
    test(`stays hidden when ${name}`, async ({ page }) => {
      await mockApi([ticket()]).install(page);
      await page.route(LIST_PAGES, (route) => route.fulfill(reply));
      await page.goto("/");
      await expect(page.locator(".app-header")).toHaveAttribute("data-other-pages", "false");
      await expect(page.getByTestId("all-pages")).toBeHidden();
    });
  }
});
