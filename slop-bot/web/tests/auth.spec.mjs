import { test, expect } from "../../../dev-tools/browser/fixture.mjs";
import { mockApi, ticket } from "./helpers.mjs";

const card = (page, id) => page.locator(`[data-testid="ticket-card"][data-ticket-id="${id}"]`);

test.describe("authentication", () => {
  test("sends a stored token as a bearer header", async ({ page }) => {
    await page.addInitScript(() => localStorage.setItem("slopToken", "good-token"));
    const api = mockApi([ticket({ id: "1", title: "Private ticket" })], { token: "good-token" });
    await api.install(page);
    await page.goto("/");

    await expect(card(page, "1")).toBeVisible();
    expect(api.last("GET", "/v1/tickets").authorization).toBe("Bearer good-token");
    await expect(page.getByTestId("token-dialog")).toHaveCount(0);
  });

  test("prompts for a token on 401, retries the request and stores it", async ({ page }) => {
    const api = mockApi([ticket({ id: "1", title: "Private ticket" })], { token: "good-token" });
    await api.install(page);
    await page.goto("/");

    const dialog = page.getByTestId("token-dialog");
    await expect(dialog).toBeVisible();
    await expect(dialog.getByTestId("token-reason")).toContainText("401");
    expect(api.count("GET", "/v1/tickets")).toBe(1);
    expect(api.last("GET", "/v1/tickets").authorization).toBeNull();

    await dialog.getByTestId("token-input").fill("good-token");
    await dialog.getByTestId("token-save").click();

    await expect(dialog).toHaveCount(0);
    await expect(card(page, "1")).toBeVisible();
    await expect(card(page, "1")).toContainText("Private ticket");
    expect(await page.evaluate(() => localStorage.getItem("slopToken"))).toBe("good-token");
    await expect.poll(() => api.count("GET", "/v1/tickets")).toBeGreaterThanOrEqual(2);
    expect(api.last("GET", "/v1/tickets").authorization).toBe("Bearer good-token");
  });

  test("cancelling the token prompt shows the error state with a set-token action", async ({ page }) => {
    const api = mockApi([ticket({ id: "1", title: "Private ticket" })], { token: "good-token" });
    await api.install(page);
    await page.goto("/");

    await expect(page.getByTestId("token-dialog")).toBeVisible();
    await page.getByTestId("token-dialog").getByTestId("token-cancel").click();
    await expect(page.getByTestId("token-dialog")).toHaveCount(0);

    const error = page.getByTestId("error");
    await expect(error).toBeVisible();
    await expect(error.getByTestId("error-message")).toContainText("Not authenticated");

    await error.getByTestId("error-token").click();
    const dialog = page.getByTestId("token-dialog");
    await expect(dialog).toBeVisible();
    await dialog.getByTestId("token-input").fill("good-token");
    await dialog.getByTestId("token-save").click();

    await expect(dialog).toHaveCount(0);
    await expect(card(page, "1")).toBeVisible();
    expect(await page.evaluate(() => localStorage.getItem("slopToken"))).toBe("good-token");
  });
});
