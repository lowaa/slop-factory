import { test, expect } from "../../../dev-tools/browser/fixture.mjs";
import { mockApi, ticket } from "./helpers.mjs";

const at = (minute) => `2026-01-01T00:${String(minute).padStart(2, "0")}:00.000Z`;

test.describe("activity dropdown", () => {
  test("sits right of Inbox and lists ticket/agent events newest first", async ({ page }) => {
    const api = mockApi(
      [
        ticket({ id: "1", title: "Build the app" }),
        ticket({ id: "4", title: "Write tests" }),
      ],
      {
        activity: [
          { seq: 1, at: at(1), type: "ticket.created", ticket: "1", payload: { kind: "created", by: { kind: "user" } } },
          { seq: 2, at: at(5), type: "ticket.updated", ticket: "1", agent: "t1-lead", payload: { kind: "updated", by: { kind: "agent", agent: "t1-lead", ticket: "1" } } },
          { seq: 3, at: at(10), type: "agent.state", ticket: "1", agent: "t1-lead", payload: { from: "working", to: "waiting_merge", reason: "ready to merge" } },
          { seq: 4, at: at(15), type: "agent.parked", ticket: "4", agent: "t4-dev", payload: { state: "idle" } },
          { seq: 5, at: at(20), type: "ticket.assigned", ticket: "4", payload: { kind: "assigned", by: { kind: "user" } } },
        ],
      },
    );
    await api.install(page);
    await page.goto("/");

    const activityBtn = page.getByTestId("activity-button");
    const inboxBtn = page.getByTestId("inbox-button");
    await expect(activityBtn).toBeVisible();
    const activityBox = await activityBtn.boundingBox();
    const inboxBox = await inboxBtn.boundingBox();
    expect(activityBox.x).toBeGreaterThan(inboxBox.x);

    await activityBtn.click();
    const panel = page.getByTestId("activity");
    await expect(panel).toBeVisible();
    const rows = panel.getByTestId("activity-row");
    await expect(rows).toHaveCount(5);
    await expect(rows.nth(0)).toHaveAttribute("data-seq", "5");
    await expect(rows.nth(1)).toHaveAttribute("data-seq", "4");
    await expect(rows.nth(4)).toHaveAttribute("data-seq", "1");
    await expect(rows.nth(0).getByTestId("activity-type")).toHaveText("Ticket assigned");
    await expect(rows.nth(0).getByTestId("activity-ticket")).toContainText("#4 · Write tests");
    await expect(rows.nth(0).getByTestId("activity-detail")).toContainText("by you");
    await expect(rows.nth(1).getByTestId("activity-type")).toHaveText("Agent parked");
    await expect(rows.nth(1).getByTestId("activity-detail")).toContainText("agent t4-dev");
    await expect(rows.nth(1).getByTestId("activity-detail")).toContainText("was Idle");
    await expect(rows.nth(2).getByTestId("activity-type")).toHaveText("Agent state");
    await expect(rows.nth(2).getByTestId("activity-detail")).toContainText("Working → Waiting Merge");
    await expect(rows.nth(3).getByTestId("activity-detail")).toContainText("by agent t1-lead (ticket #1)");
    await expect(rows.nth(4).getByTestId("activity-detail")).toContainText("by you");

    await rows.nth(0).click();
    await expect(panel).toBeHidden();
    await expect(page.getByTestId("ticket-drawer")).toBeVisible();
    await expect(page.getByTestId("ticket-drawer")).toContainText("#4");
  });

  test("shows an empty state and closes on outside click", async ({ page }) => {
    const api = mockApi([ticket({ id: "1" })]);
    await api.install(page);
    await page.goto("/");
    await page.getByTestId("activity-button").click();
    await expect(page.getByTestId("activity-empty")).toContainText("No activity yet");
    await page.locator(".app-header").click({ position: { x: 10, y: 10 } });
    await expect(page.getByTestId("activity")).toBeHidden();
  });
});
