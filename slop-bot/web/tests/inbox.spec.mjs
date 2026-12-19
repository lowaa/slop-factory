import { test, expect } from "../../../dev-tools/browser/fixture.mjs";
import { mockApi } from "./helpers.mjs";

test.describe("inbox", () => {
  test("shows unread count, opens the popover and acknowledges messages", async ({ page }) => {
    const stamp = "2026-01-01T00:00:00.000Z";
    const api = mockApi([], {
      inbox: [
        { id: 1, from: "t11-ac25e425bc3dad4a", to: "user", kind: "tell", body: "PR merged for **ticket 12**", status: "unread", created_at: stamp },
        { id: 2, from: "t12-97e1d7a06a136cd1", to: "user", kind: "tell", body: "Review done", status: "unread", created_at: stamp },
      ],
    });
    await api.install(page);
    await page.goto("/");

    const count = page.getByTestId("inbox-count");
    await expect(count).toBeVisible();
    await expect(count).toHaveText("2");
    await page.getByTestId("inbox-button").click();
    const inbox = page.getByTestId("inbox");
    await expect(inbox).toBeVisible();
    await expect(inbox.getByTestId("inbox-item")).toHaveCount(2);
    await expect(inbox.getByTestId("inbox-item").first().locator("strong")).toHaveText("ticket 12");
    await expect(inbox.getByTestId("inbox-item").nth(1)).toContainText("Review done");
    await expect.poll(() => api.count("POST", "/v1/inbox/ack")).toBe(1);
    expect(api.last("POST", "/v1/inbox/ack").body).toEqual({ ids: [1, 2] });
    await expect(count).toBeHidden();

    const reply = inbox.getByTestId("inbox-item").first().getByTestId("inbox-reply-input");
    await reply.fill("on it");
    await inbox.getByTestId("inbox-item").first().getByTestId("inbox-reply-send").click();
    await expect.poll(() => api.count("POST", "/v1/tell")).toBe(1);
    expect(api.last("POST", "/v1/tell").body).toEqual({ to: "t11-ac25e425bc3dad4a", text: "on it" });

    await inbox.getByTestId("inbox-close").click();
    await expect(inbox).toBeHidden();
    await page.getByTestId("inbox-button").click();
    await expect(inbox).toBeVisible();
    await expect(inbox.getByTestId("inbox-item")).toHaveCount(2);
    expect(api.count("POST", "/v1/inbox/ack")).toBe(1);
  });

  test("closes on an outside click", async ({ page }) => {
    const api = mockApi([], {
      inbox: [{ id: 1, from: "t11", to: "user", kind: "tell", body: "hi", status: "unread", created_at: "2026-01-01T00:00:00.000Z" }],
    });
    await api.install(page);
    await page.goto("/");
    await page.getByTestId("inbox-button").click();
    await expect(page.getByTestId("inbox")).toBeVisible();
    await page.locator(".app-header").click({ position: { x: 10, y: 10 } });
    await expect(page.getByTestId("inbox")).toBeHidden();
  });
});
