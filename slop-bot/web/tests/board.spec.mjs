import { test, expect } from "../../../dev-tools/browser/fixture.mjs";
import { mockApi, ticket, comment, setVisibilityInPage, REPO } from "./helpers.mjs";

test.describe("kanban board", () => {
  test("columns tickets by workflow stage and falls back to status", async ({ page }) => {
    const api = mockApi([
      ticket({ id: "1", status: "open", workflow: { kind: "epic", role: "lead", stage: "lead_intake" } }),
      ticket({ id: "2", status: "preparing", workflow: { kind: "task", role: "dev", stage: "dev_ready" } }),
      ticket({ id: "3", status: "in_progress", workflow: { kind: "task", role: "dev", stage: "dev_working" } }),
      ticket({ id: "4", status: "in_progress", workflow: { kind: "task", role: "review", stage: "in_review" } }),
      ticket({ id: "5", status: "in_progress", workflow: { kind: "task", role: "review", stage: "reviewing" } }),
      ticket({ id: "6", status: "in_progress", workflow: { kind: "task", role: "dev", stage: "changes_requested" } }),
      ticket({ id: "7", status: "in_progress", workflow: { kind: "task", role: "dev", stage: "approved" } }),
      ticket({ id: "8", status: "in_progress", workflow: { kind: "task", role: "dev", stage: "merging" } }),
      ticket({ id: "9", status: "done", workflow: { kind: "task", role: "dev", stage: "done" } }),
      // No workflow object: the status decides the column.
      ticket({ id: "10", status: "in_progress" }),
      ticket({ id: "11", status: "discussion" }),
      ticket({ id: "12", status: "cancelled" }),
      ticket({ id: "13", status: "open" }),
      // A stage without its own column (blocked) waits in the backlog and is flagged.
      ticket({
        id: "14",
        status: "open",
        workflow: { kind: "task", role: "", stage: "blocked" },
        blocked_by: [{ id: "2", title: "Waiting", status: "in_progress" }],
      }),
    ]);
    await api.install(page);
    await page.goto("/");

    const card = (id) => page.locator(`[data-testid="ticket-card"][data-ticket-id="${id}"]`);
    await expect(card("1")).toBeVisible();

    await expect(page.getByTestId("column-backlog")).toContainText("Backlog / Ready");
    await expect(page.getByTestId("column-in_progress")).toContainText("In Progress");
    await expect(page.getByTestId("column-in_review")).toContainText("In Review");
    await expect(page.getByTestId("column-changes_requested")).toContainText("Changes Requested");
    await expect(page.getByTestId("column-ready_to_merge")).toContainText("Ready to Merge");
    await expect(page.getByTestId("column-done")).toContainText("Done");

    const expected = {
      backlog: ["1", "2", "13", "14"],
      in_progress: ["3", "10"],
      in_review: ["4", "5"],
      changes_requested: ["6", "11"],
      ready_to_merge: ["7", "8"],
      done: ["9", "12"],
    };
    for (const [column, ids] of Object.entries(expected)) {
      const columnEl = page.getByTestId(`column-${column}`);
      await expect(columnEl.locator('[data-testid="ticket-card"]')).toHaveCount(ids.length);
      for (const id of ids) {
        await expect(columnEl.locator(`[data-ticket-id="${id}"]`)).toBeVisible();
      }
      await expect(columnEl.getByTestId(`column-count-${column}`)).toHaveText(String(ids.length));
    }
    await expect(card("14").getByTestId("blocked-badge")).toBeVisible();
  });

  test("shows role, epic, assignee, repos, PR link and comment count on cards", async ({ page }) => {
    const api = mockApi([
      ticket({
        id: "1",
        title: "Kanban epic",
        workflow: { kind: "epic", role: "lead", stage: "lead_intake" },
      }),
      ticket({
        id: "2",
        title: "Build the board",
        status: "in_progress",
        assignee: "maintainer",
        parent: "1",
        repos: [REPO, "lowaa/go-server-kit", "lowaa/home-ops"],
        workflow: { kind: "task", role: "dev", stage: "dev_working", epic_id: "1", pr: 42 },
        urgent: true,
        urgent_reason: "blocks release",
        comments: [comment("c1", { kind: "user" }, "one"), comment("c2", { kind: "agent", agent: "dev" }, "two")],
      }),
    ]);
    await api.install(page);
    await page.goto("/");

    const card = page.locator('[data-testid="ticket-card"][data-ticket-id="2"]');
    await expect(card).toBeVisible();
    await expect(card.getByTestId("role-badge")).toHaveText("Dev");
    await expect(card.getByTestId("epic-badge")).toContainText("#1");
    await expect(card.getByTestId("epic-badge")).toContainText("Kanban epic");
    await expect(card.getByTestId("urgent-badge")).toContainText("blocks release");
    await expect(card.getByTestId("card-assignee")).toHaveText("maintainer");
    await expect(card).toContainText("slop-factory");
    await expect(card).toContainText("go-server-kit");
    await expect(card.getByTestId("card-pr-link")).toHaveText("slop-factory #42");
    await expect(card.getByTestId("card-pr-link")).toHaveAttribute(
      "href",
      `https://github.com/${REPO}/pull/42`,
    );
    await expect(card.getByTestId("card-comments")).toContainText("2");
  });

  test("qualifies PR links with the repository from the URL", async ({ page }) => {
    const api = mockApi([
      ticket({
        id: "4",
        title: "Home ops change",
        repos: ["lowaa/slop-hello"],
        workflow: { kind: "task", role: "dev", stage: "in_review", pr: "https://github.com/initialed85/home-ops/pull/4" },
      }),
    ]);
    await api.install(page);
    await page.goto("/");
    const link = page.locator('[data-testid="ticket-card"][data-ticket-id="4"]').getByTestId("card-pr-link");
    await expect(link).toHaveText("home-ops #4");
    await expect(link).toHaveAttribute("href", "https://github.com/initialed85/home-ops/pull/4");
  });

  test("shows a loading state while the first fetch is pending", async ({ page }) => {
    let release;
    const gate = new Promise((resolve) => {
      release = resolve;
    });
    await page.route("**/v1/tickets", async (route) => {
      await gate;
      await route.fulfill({ status: 200, contentType: "application/json", body: "[]" });
    });
    await page.goto("/");
    await expect(page.getByTestId("loading")).toBeVisible();
    await expect(page.getByTestId("loading")).toContainText("Loading tickets");
    release();
    await expect(page.getByTestId("empty")).toBeVisible();
    await expect(page.getByTestId("loading")).toHaveCount(0);
  });

  test("shows the empty state, a banner when a refresh fails, and recovers on retry", async ({ page }) => {
    let mode = "empty";
    const api = mockApi([ticket({ id: "1", title: "Recovered ticket" })]);
    await api.install(page);
    // Registered after the mock, so this handler runs first and falls back.
    await page.route("**/v1/tickets", async (route) => {
      if (route.request().method() !== "GET") return route.fallback();
      if (mode === "empty") {
        return route.fulfill({ status: 200, contentType: "application/json", body: "[]" });
      }
      if (mode === "error") {
        return route.fulfill({
          status: 500,
          contentType: "application/json",
          body: JSON.stringify({ error: "daemon unavailable" }),
        });
      }
      return route.fallback();
    });

    await page.goto("/");
    await expect(page.getByTestId("empty")).toBeVisible();
    await expect(page.getByTestId("board")).toBeHidden();

    // A failed refresh keeps what is on screen and raises a dismissible banner.
    mode = "error";
    await page.getByTestId("refresh").click();
    const banner = page.getByTestId("banner");
    await expect(banner).toBeVisible();
    await expect(banner.getByTestId("banner-text")).toContainText("daemon unavailable");
    await expect(page.getByTestId("empty")).toBeVisible();

    mode = "ok";
    await page.getByTestId("refresh").click();
    await expect(page.getByTestId("board")).toBeVisible();
    await expect(banner).toBeHidden();
    await expect(page.locator('[data-testid="ticket-card"][data-ticket-id="1"]')).toBeVisible();
  });

  test("shows the error state when the first load fails and recovers on retry", async ({ page }) => {
    let fail = true;
    const api = mockApi([ticket({ id: "1", title: "Recovered ticket" })]);
    await api.install(page);
    await page.route("**/v1/tickets", async (route) => {
      if (route.request().method() !== "GET" || !fail) return route.fallback();
      return route.fulfill({
        status: 500,
        contentType: "application/json",
        body: JSON.stringify({ error: "daemon unavailable" }),
      });
    });

    await page.goto("/");
    const error = page.getByTestId("error");
    await expect(error).toBeVisible();
    await expect(error.getByTestId("error-message")).toContainText("daemon unavailable");
    await expect(page.getByTestId("board")).toBeHidden();

    fail = false;
    await page.getByTestId("retry").click({ force: true });
    await expect(page.getByTestId("board")).toBeVisible();
    await expect(error).toHaveCount(0);
    await expect(page.locator('[data-testid="ticket-card"][data-ticket-id="1"]')).toBeVisible();
  });

  test("polls every 3s while visible, pauses while hidden, and refreshes on return", async ({ page }) => {
    await page.clock.install();
    const api = mockApi([ticket({ id: "1", title: "First title" })]);
    await api.install(page);
    await page.goto("/");

    const card = page.locator('[data-testid="ticket-card"][data-ticket-id="1"]');
    await expect(card).toBeVisible();
    await expect.poll(() => api.count("GET", "/v1/tickets")).toBe(1);

    // The daemon changes a ticket: the next poll tick picks it up.
    api.setTickets([
      ticket({ id: "1", title: "Updated by daemon" }),
      ticket({ id: "2", title: "Filed meanwhile" }),
    ]);
    await page.clock.fastForward(3050);
    await expect.poll(() => api.count("GET", "/v1/tickets")).toBe(2);
    await expect(page.locator('[data-testid="ticket-card"][data-ticket-id="1"]')).toContainText(
      "Updated by daemon",
    );
    await expect(page.locator('[data-testid="ticket-card"][data-ticket-id="2"]')).toBeVisible();

    // While the tab is hidden the poll timer must not fetch.
    await page.evaluate(setVisibilityInPage, "hidden");
    const whileHidden = api.count("GET", "/v1/tickets");
    await page.clock.fastForward(9000);
    await new Promise((resolve) => setTimeout(resolve, 250));
    expect(api.count("GET", "/v1/tickets")).toBe(whileHidden);

    // Coming back to the tab refreshes immediately rather than waiting a tick.
    await page.evaluate(setVisibilityInPage, "visible");
    await expect.poll(() => api.count("GET", "/v1/tickets")).toBe(whileHidden + 1);
  });
});
