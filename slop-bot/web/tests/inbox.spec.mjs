import { test, expect } from "../../../dev-tools/browser/fixture.mjs";
import { mockApi, ticket } from "./helpers.mjs";

test.describe("inbox", () => {
  test("groups by conversation, replies, and keeps history", async ({ page }) => {
    const stamp = "2026-01-01T00:00:00.000Z";
    const api = mockApi([], {
      inbox: [
        { id: 1, from: "t11-ac25e425bc3dad4a", to: "user", kind: "tell", body: "first from lead", status: "unread", answerable: true, created_at: stamp },
        { id: 2, from: "t12-97e1d7a06a136cd1", to: "user", kind: "tell", body: "Review done", status: "unread", answerable: true, created_at: stamp },
        { id: 3, from: "t11-ac25e425bc3dad4a", to: "user", kind: "tell", body: "PR merged for **ticket 12**", status: "unread", answerable: true, created_at: stamp },
      ],
    });
    await api.install(page);
    await page.goto("/");

    await expect(page.getByTestId("inbox-count")).toHaveText("3");
    await page.getByTestId("inbox-button").click();
    const inbox = page.getByTestId("inbox");
    const rows = inbox.getByTestId("inbox-conversation");
    await expect(rows).toHaveCount(2);
    await expect(rows.nth(0)).toHaveAttribute("data-peer", "t11-ac25e425bc3dad4a");
    await expect(rows.nth(0)).toContainText("PR merged for ticket 12");
    await expect(rows.nth(0).getByTestId("inbox-unread")).toHaveText("2");
    await expect(rows.nth(1)).toHaveAttribute("data-peer", "t12-97e1d7a06a136cd1");
    await expect(rows.nth(1)).toContainText("Review done");
    await expect(inbox.getByTestId("inbox-reply-input")).toHaveCount(0);
    expect(api.count("POST", "/v1/inbox/ack")).toBe(0);

    await rows.nth(1).click();
    await expect.poll(() => api.count("POST", "/v1/inbox/ack")).toBe(1);
    expect(api.last("POST", "/v1/inbox/ack").body).toEqual({ ids: [2] });
    await expect(page.getByTestId("inbox-count")).toHaveText("2");
    await expect(inbox.getByTestId("inbox-item")).toHaveCount(1);
    await expect(inbox.getByTestId("inbox-item")).toContainText("Review done");
    const reply = inbox.getByTestId("inbox-reply-input");
    await reply.fill("on it");
    await inbox.getByTestId("inbox-reply-send").click();
    await expect.poll(() => api.count("POST", "/v1/tell")).toBe(1);
    expect(api.last("POST", "/v1/tell").body).toEqual({ to: "t12-97e1d7a06a136cd1", text: "on it" });
    await expect(inbox.getByTestId("inbox-item")).toHaveCount(2);
    await expect(inbox.getByTestId("inbox-item").nth(1)).toContainText("on it");

    await inbox.getByTestId("inbox-back").click();
    await expect(inbox.getByTestId("inbox-conversation")).toHaveCount(2);
    await inbox.locator('[data-testid="inbox-conversation"][data-peer="t11-ac25e425bc3dad4a"]').click();
    await expect.poll(() => api.count("POST", "/v1/inbox/ack")).toBe(2);
    expect(api.last("POST", "/v1/inbox/ack").body).toEqual({ ids: [1, 3] });
    await expect(page.getByTestId("inbox-count")).toBeHidden();
    await expect(inbox.getByTestId("inbox-item")).toHaveCount(2);
    await expect(inbox.getByTestId("inbox-item").nth(0)).toContainText("first from lead");
    await expect(inbox.getByTestId("inbox-item").nth(1).locator("strong")).toHaveText("ticket 12");

    await inbox.getByTestId("inbox-close").click();
    await expect(inbox).toBeHidden();
    await page.getByTestId("inbox-button").click();
    await expect(inbox.getByTestId("inbox-conversation")).toHaveCount(2);
    await expect(page.getByTestId("inbox-count")).toBeHidden();
    expect(api.count("POST", "/v1/inbox/ack")).toBe(2);
  });

  test("falls back to a ticket comment when the peer agent has finished", async ({ page }) => {
    const peer = "t14-91b20e4afa5dd91f";
    const api = mockApi([ticket({ id: "14", title: "Deployed" })], {
      inbox: [
        { id: 1, from: peer, to: "user", kind: "tell", body: "Done", ticket: "14", status: "unread", answerable: true, created_at: "2026-01-01T00:00:00.000Z" },
      ],
      endedPeers: [peer],
    });
    await api.install(page);
    await page.goto("/");
    await page.getByTestId("inbox-button").click();
    await page.getByTestId("inbox-conversation").click();
    await page.getByTestId("inbox-reply-input").fill("mark the epic done");
    await page.getByTestId("inbox-reply-send").click();
    await expect.poll(() => api.count("POST", "/v1/tickets/14/comments")).toBe(1);
    expect(api.last("POST", "/v1/tickets/14/comments").body).toEqual({ body: "mark the epic done" });
    await expect(page.getByTestId("inbox-reply-note")).toContainText("posted your reply as a comment on ticket #14");
  });

  test("hides unanswerable sessions unless show unanswerable is checked", async ({ page }) => {
    const ended = "t14-91b20e4afa5dd91f";
    const live = "t11-ac25e425bc3dad4a";
    const api = mockApi([ticket({ id: "14", title: "Deployed" })], {
      inbox: [
        { id: 1, from: live, to: "user", kind: "tell", body: "live message", status: "unread", answerable: true, created_at: "2026-01-01T00:00:00.000Z" },
        { id: 2, from: ended, to: "user", kind: "tell", body: "old message", ticket: "14", status: "unread", answerable: false, created_at: "2026-01-01T00:00:00.000Z" },
      ],
    });
    await api.install(page);
    await page.goto("/");
    await expect(page.getByTestId("inbox-count")).toHaveText("1");
    await page.getByTestId("inbox-button").click();
    const inbox = page.getByTestId("inbox");
    await expect(inbox.getByTestId("inbox-conversation")).toHaveCount(1);
    await expect(inbox.getByTestId("inbox-conversation")).toHaveAttribute("data-peer", live);
    const toggle = inbox.getByTestId("inbox-show-ended");
    await expect(toggle).not.toBeChecked();
    await toggle.check();
    await expect(inbox.getByTestId("inbox-conversation")).toHaveCount(2);
    const row = inbox.locator(`[data-testid="inbox-conversation"][data-peer="${ended}"]`);
    await expect(row.getByTestId("inbox-ended")).toHaveText("ended");
    await row.click();
    await expect(inbox.getByTestId("inbox-reply-input")).toHaveCount(0);
    await expect(inbox.getByTestId("inbox-ended-note")).toContainText("This session has ended");
    await inbox.getByTestId("inbox-open-ticket").click();
    await expect(page.getByTestId("ticket-drawer")).toBeVisible();
    await expect(page.getByTestId("ticket-drawer")).toContainText("#14");
    await expect(inbox).toBeHidden();
  });

  test("closes on an outside click", async ({ page }) => {
    const api = mockApi([], {
      inbox: [{ id: 1, from: "t11", to: "user", kind: "tell", body: "hi", status: "unread", answerable: true, created_at: "2026-01-01T00:00:00.000Z" }],
    });
    await api.install(page);
    await page.goto("/");
    await page.getByTestId("inbox-button").click();
    await expect(page.getByTestId("inbox")).toBeVisible();
    await page.locator(".app-header").click({ position: { x: 10, y: 10 } });
    await expect(page.getByTestId("inbox")).toBeHidden();
  });
});
