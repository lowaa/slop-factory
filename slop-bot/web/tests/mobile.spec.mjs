import { test, expect } from "../../../dev-tools/browser/fixture.mjs";
import { mockApi, ticket, comment, REPO } from "./helpers.mjs";

const WIDTH = 390;
const HEIGHT = 844;

function mobileTickets() {
  return [
    ticket({
      id: "1",
      title:
        "A very long ticket title that would overflow the viewport if it were not allowed to wrap across lines",
      body: "Long description text. ".repeat(30),
      status: "in_progress",
      assignee: "maintainer-with-a-long-name",
      parent: "99",
      repos: [REPO, "lowaa/go-server-kit-with-a-long-name"],
      workflow: { kind: "task", role: "dev", stage: "dev_working", epic_id: "99", pr: 12345 },
      urgent: true,
      urgent_reason: "blocks the release",
      blocked_by: [{ id: "2", title: "Blocker", status: "in_progress" }],
      comments: [comment("c1", { kind: "user" }, "A long comment body that must wrap instead of pushing the drawer wider. ".repeat(5))],
      reviews: [
        {
          repo: REPO,
          url: `https://github.com/${REPO}/pull/12345`,
          number: 12345,
          state: "open",
          branch: "slop-bot/a-very-long-branch-name-that-goes-on-and-on",
        },
      ],
      harnesses: [{ agent: "dev-2", spec: { harness: "codex", model: "gpt-5.6-luna", effort: "high" }, state: "running" }],
      github_issue: { repo: REPO, number: 946, url: `https://github.com/${REPO}/issues/946` },
    }),
    ticket({
      id: "2",
      title: "Backlog ticket with a long title that should wrap onto more than one line on a phone",
      status: "open",
      workflow: { kind: "task", role: "lead", stage: "dev_ready" },
    }),
    ticket({ id: "3", title: "In review ticket", status: "in_progress", workflow: { kind: "task", role: "review", stage: "in_review" } }),
    ticket({ id: "4", title: "Changes requested ticket", status: "in_progress", workflow: { kind: "task", role: "dev", stage: "changes_requested" } }),
    ticket({ id: "5", title: "Approved ticket", status: "in_progress", workflow: { kind: "task", role: "dev", stage: "approved" } }),
    ticket({ id: "6", title: "Done ticket", status: "done", workflow: { kind: "task", role: "dev", stage: "done" } }),
  ];
}

test.describe("mobile layout (390x844)", () => {
  test.skip(({ isMobile }) => !isMobile, "mobile viewport layout checks");

  test("board has no horizontal page overflow and scrolls columns inside itself", async ({ page }) => {
    const api = mockApi(mobileTickets());
    await api.install(page);
    await page.goto("/");

    await expect(page.getByTestId("board")).toBeVisible();
    await expect(page.locator('[data-testid="ticket-card"]')).toHaveCount(6);

    const metrics = await page.evaluate(() => ({
      doc: document.documentElement.scrollWidth,
      body: document.body.scrollWidth,
      inner: window.innerWidth,
      height: window.innerHeight,
    }));
    expect(metrics.inner).toBe(WIDTH);
    expect(metrics.height).toBe(HEIGHT);
    expect(metrics.doc).toBeLessThanOrEqual(metrics.inner);
    expect(metrics.body).toBeLessThanOrEqual(metrics.inner);

    // The board is the one scroll container: every column is reachable.
    const board = page.getByTestId("board");
    const boardMetrics = await board.evaluate((el) => ({ scrollWidth: el.scrollWidth, clientWidth: el.clientWidth }));
    expect(boardMetrics.scrollWidth).toBeGreaterThan(boardMetrics.clientWidth);

    const firstCard = await page.locator('[data-ticket-id="2"]').boundingBox();
    expect(firstCard.x).toBeGreaterThanOrEqual(0);
    expect(firstCard.x + firstCard.width).toBeLessThanOrEqual(WIDTH);

    await board.evaluate((el) => {
      el.scrollLeft = el.scrollWidth;
    });
    await expect(page.getByTestId("column-done")).toBeInViewport();
    await expect(page.getByTestId("column-backlog")).not.toBeInViewport();

    // Scrolling the board must not widen the page.
    const after = await page.evaluate(() => document.documentElement.scrollWidth);
    expect(after).toBeLessThanOrEqual(WIDTH);

    // Header action buttons are touch-friendly.
    for (const id of ["new-ticket", "refresh", "settings"]) {
      const box = await page.getByTestId(id).boundingBox();
      expect(box.height, `${id} height`).toBeGreaterThanOrEqual(40);
    }
  });

  test("dialogs and the ticket drawer fit the viewport", async ({ page }) => {
    const api = mockApi(mobileTickets());
    await api.install(page);
    await page.goto("/");
    await expect(page.getByTestId("board")).toBeVisible();

    // Create dialog
    await page.getByTestId("new-ticket").click();
    const dialog = page.getByTestId("create-ticket-dialog");
    await expect(dialog).toBeVisible();
    const dialogBox = await dialog.boundingBox();
    expect(dialogBox.x).toBeGreaterThanOrEqual(0);
    expect(dialogBox.y).toBeGreaterThanOrEqual(0);
    expect(dialogBox.x + dialogBox.width).toBeLessThanOrEqual(WIDTH + 0.5);
    expect(dialogBox.y + dialogBox.height).toBeLessThanOrEqual(HEIGHT + 0.5);
    const submitBox = await dialog.getByTestId("form-submit").boundingBox();
    expect(submitBox.height).toBeGreaterThanOrEqual(40);
    await expect(dialog.getByTestId("form-submit")).toBeInViewport();
    await dialog.getByTestId("form-cancel").click();
    await expect(dialog).toHaveCount(0);

    // Ticket drawer
    await page.locator('[data-ticket-id="1"]').click();
    const drawer = page.getByTestId("ticket-drawer");
    await expect(drawer).toBeVisible();
    await expect(drawer.getByTestId("drawer-title")).toContainText("A very long ticket title");
    const drawerBox = await drawer.boundingBox();
    expect(drawerBox.x).toBeGreaterThanOrEqual(0);
    expect(drawerBox.y).toBeGreaterThanOrEqual(0);
    expect(drawerBox.x + drawerBox.width).toBeLessThanOrEqual(WIDTH + 0.5);
    expect(drawerBox.y + drawerBox.height).toBeLessThanOrEqual(HEIGHT + 0.5);
    const closeBox = await drawer.getByTestId("drawer-close").boundingBox();
    expect(closeBox.height).toBeGreaterThanOrEqual(40);

    // No page overflow with the drawer open, and the comment form is usable.
    const overflow = await page.evaluate(() => ({
      doc: document.documentElement.scrollWidth,
      body: document.body.scrollWidth,
      inner: window.innerWidth,
    }));
    expect(overflow.doc).toBeLessThanOrEqual(overflow.inner);
    expect(overflow.body).toBeLessThanOrEqual(overflow.inner);
    await drawer.getByTestId("comment-input").scrollIntoViewIfNeeded();
    await drawer.getByTestId("comment-input").fill("From my phone");
    await expect(drawer.getByTestId("comment-submit")).toBeInViewport();

    // Edit dialog also fits.
    await drawer.getByTestId("ticket-edit").click();
    const editDialog = page.getByTestId("edit-ticket-dialog");
    await expect(editDialog).toBeVisible();
    const editBox = await editDialog.boundingBox();
    expect(editBox.x).toBeGreaterThanOrEqual(0);
    expect(editBox.y).toBeGreaterThanOrEqual(0);
    expect(editBox.x + editBox.width).toBeLessThanOrEqual(WIDTH + 0.5);
    expect(editBox.y + editBox.height).toBeLessThanOrEqual(HEIGHT + 0.5);
    await expect(editDialog.getByTestId("github-lock-hint")).toBeVisible();

    // And the page still doesn't overflow while a modal is on top of the drawer.
    const finalOverflow = await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth);
    expect(finalOverflow).toBe(true);
  });
});
