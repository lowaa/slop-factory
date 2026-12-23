import { test, expect } from "../../../dev-tools/browser/fixture.mjs";
import { mockApi, ticket } from "./helpers.mjs";

const LIST_PAGES = "**/api/slopbot.web.v1.WebService/ListPages";

const CONSOLE = { id: "console", name: "Console", summary: "Run agents", path: "/manage/" };
const KANBAN = { id: "kanban", name: "Kanban", summary: "See tickets", path: "/kanban/" };

function staysHidden(title, reply) {
  test(title, async ({ page }) => {
    await mockApi([ticket()]).install(page);
    await page.route(LIST_PAGES, (route) => route.fulfill(reply));
    await page.goto("/");
    await expect(page.locator(".app-header")).toHaveAttribute("data-other-pages", "false");
    await expect(page.getByTestId("all-pages")).toBeHidden();
  });
}

test.describe("link back to the landing page", () => {
  test("shows when the daemon has another page", async ({ page }) => {
    await mockApi([ticket()]).install(page);
    let request;
    await page.route(LIST_PAGES, async (route) => {
      request = route.request();
      await route.fulfill({ json: { pages: [CONSOLE, KANBAN] } });
    });
    await page.goto("/");
    const link = page.getByTestId("all-pages");
    await expect(link).toBeVisible();
    await expect(link).toHaveAttribute("href", "/");
    expect(request.method()).toBe("POST");
    expect(request.headers()["connect-protocol-version"]).toBe("1");
  });

  staysHidden("stays hidden when the kanban is the only page", { json: { pages: [KANBAN] } });
  staysHidden("stays hidden when the web API isn't there", { status: 404, body: "" });
});
