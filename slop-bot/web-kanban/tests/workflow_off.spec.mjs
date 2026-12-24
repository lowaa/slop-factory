import { test, expect } from "../../../dev-tools/browser/fixture.mjs";
import { mockApi, REPO, ticket } from "./helpers.mjs";

const pr = (state) => [{ repo: REPO, number: 7, state, url: `https://github.com/${REPO}/pull/7` }];

const tickets = () => [
  ticket({ id: "1", title: "Waiting", status: "open" }),
  ticket({ id: "2", title: "Working", status: "in_progress" }),
  ticket({ id: "3", title: "PR open", status: "in_progress", reviews: pr("open") }),
  ticket({ id: "4", title: "PR closed", status: "in_progress", reviews: pr("closed") }),
  ticket({ id: "5", title: "Merged", status: "done", reviews: pr("merged") }),
  ticket({ id: "6", title: "Done with a PR left open", status: "done", reviews: pr("open") }),
  ticket({ id: "7", title: "In discussion", status: "discussion", reviews: pr("open") }),
];

const COLUMNS = {
  backlog: ["1"],
  in_progress: ["2", "4"],
  in_review: ["3"],
  changes_requested: ["7"],
  done: ["5", "6"],
};

test.describe("with the workflow off", () => {
  test("an open PR is what puts a ticket in review, and nothing is approved", async ({ page }) => {
    const api = mockApi(tickets(), { workflow: false });
    await api.install(page);
    await page.goto("/");
    for (const [column, ids] of Object.entries(COLUMNS)) {
      const cards = page.getByTestId(`column-${column}`).getByTestId("ticket-card");
      await expect(cards).toHaveCount(ids.length);
      expect(await cards.evaluateAll((els) => els.map((el) => el.dataset.ticketId))).toEqual(ids);
    }
    await expect(page.getByTestId("column-approved")).toBeHidden();

    await page.locator('[data-testid="ticket-card"][data-ticket-id="3"]').click();
    await expect(page.getByTestId("drawer-reviews")).toBeVisible();
    await expect(page.getByTestId("review-decision")).toHaveCount(0);
    await expect(page.getByTestId("review-waiting")).toHaveCount(0);
  });

  test("the graph has the board's columns", async ({ page }) => {
    const api = mockApi(tickets(), { workflow: false });
    await api.install(page);
    await page.goto("/");
    await expect(page.getByTestId("column-in_review").getByTestId("ticket-card")).toHaveCount(1);
    await page.getByTestId("view-graph").check({ force: true });
    await expect(page.getByTestId("graph-stage-in_review")).toBeVisible();
    await expect(page.getByTestId("graph-stage-approved")).toHaveCount(0);
  });

  // A repo's own default, or the user's choice, put this one in the workflow:
  // the board shows its stage, and the approved column it may reach.
  test("a ticket in the workflow is staged while every default is off", async ({ page }) => {
    const approved = ticket({ id: "8", title: "Trial task", status: "in_progress",
      workflow: { kind: "task", role: "dev", stage: "approved" } });
    const api = mockApi([...tickets(), approved], { workflow: false });
    await api.install(page);
    await page.goto("/");
    await expect(page.getByTestId("column-approved").getByTestId("ticket-card")).toHaveCount(1);
    await expect(page.locator('[data-testid="column-approved"] [data-ticket-id="8"]')).toBeVisible();
  });

  test("the board follows the workflow being turned on", async ({ page }) => {
    const api = mockApi(tickets(), { workflow: false });
    await page.clock.install();
    await api.install(page);
    await page.goto("/");
    await expect(page.getByTestId("column-in_review").getByTestId("ticket-card")).toHaveCount(1);
    api.setWorkflow(true);
    await page.clock.runFor(3500);
    await expect(page.getByTestId("column-approved")).toBeVisible();
    await expect(page.getByTestId("column-in_review").getByTestId("ticket-card")).toHaveCount(0);
  });
});

test("ticket text can't cover the page or pass for part of it", async ({ page }) => {
  const body = [
    'Before <div style="position:fixed;inset:0;background:red" id="app" class="dialog" data-testid="ticket-card" name="x">cover</div>',
    '<p popover id="overlay-root">pop</p><dialog open>modal</dialog><video src="https://example.com/a.mp4" controls></video>',
    '<details open><summary>More</summary>inside</details>',
    "",
    "| a | b |",
    "|---|:-:|",
    "| 1 | **2** |",
  ].join("\n");
  const api = mockApi([ticket({ id: "1", body, comments: [{ id: "c1", author: { kind: "user" }, body, created_at: "2026-01-01T00:00:00Z" }] })]);
  await api.install(page);
  await page.goto("/");
  await page.getByTestId("ticket-card").click();
  for (const text of [page.getByTestId("drawer-body"), page.getByTestId("comment-body")]) {
    await expect(text).toContainText("cover");
    await expect(text.locator("details[open]")).toContainText("inside");
    await expect(text.locator("td strong")).toHaveText("2");
    await expect(text.locator("dialog, video")).toHaveCount(0);
    expect(
      await text.evaluate((el) =>
        [...el.querySelectorAll("*")].flatMap((one) => one.getAttributeNames()).filter((name) => !["open", "align"].includes(name)),
      ),
    ).toEqual([]);
  }
});
