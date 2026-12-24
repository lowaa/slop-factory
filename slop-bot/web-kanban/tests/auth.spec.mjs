import { test, expect } from "../../../dev-tools/browser/fixture.mjs";
import { mockApi, ticket } from "./helpers.mjs";

// web.token is the browser's own to ask for and to send. What reaches the page
// is only that it was refused.
test.describe("a daemon that asks for its web token", () => {
  test("says how to enter it, and recovers once it has been", async ({ page }) => {
    const api = mockApi([ticket({ id: "1", title: "Private ticket" })]);
    let refuse = true;
    await page.clock.install();
    await api.install(page);
    // As the daemon's listener answers, before any call is looked at.
    await page.route("**/api/**", (route) =>
      refuse
        ? route.fulfill({ status: 401, contentType: "application/json", body: '{"code":"unauthorized","error":"a valid token is required"}' })
        : route.fallback(),
    );
    await page.goto("/");
    await expect(page.getByTestId("error-message")).toContainText("Reload the page to enter it");
    refuse = false;
    await page.clock.runFor(3500);
    await expect(page.getByTestId("ticket-card")).toContainText("Private ticket");
  });

  test("keeps no token of its own", async ({ page }) => {
    await page.addInitScript(() => localStorage.setItem("slopToken", "from-an-old-page"));
    const api = mockApi([ticket({ id: "1" })]);
    await api.install(page);
    await page.goto("/");
    await expect(page.getByTestId("ticket-card")).toBeVisible();
    expect(api.last("ListTickets").headers.authorization).toBeUndefined();
  });
});
