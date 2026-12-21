import { test, expect } from "../../../dev-tools/browser/fixture.mjs";
import { mockApi, ticket } from "./helpers.mjs";

const ISO = "2026-01-01T00:00:00.000Z";

function sampleTickets() {
  return [
    ticket({
      id: "1",
      title: "Epic 1: Lunar Cheese",
      status: "open",
      workflow: { kind: "epic", role: "lead", stage: "lead_intake" },
    }),
    ticket({
      id: "2",
      title: "Build crater warehouse",
      status: "in_progress",
      parent: "1",
      workflow: { kind: "task", role: "dev", stage: "dev_working", epic_id: "1" },
    }),
    ticket({
      id: "3",
      title: "Ratify cheese manifesto",
      status: "done",
      parent: "1",
      workflow: { kind: "task", role: "", stage: "done", epic_id: "1" },
    }),
    ticket({
      id: "4",
      title: "Install aging caves",
      status: "open",
      parent: "1",
      workflow: { kind: "task", role: "dev", stage: "dev_ready", epic_id: "1" },
      blocked_by: [{ id: "2", title: "Build crater warehouse", status: "in_progress" }],
    }),
    ticket({
      id: "5",
      title: "Taste-test menu",
      status: "in_progress",
      parent: "1",
      workflow: { kind: "task", role: "review", stage: "in_review", epic_id: "1" },
      blocked_by: [{ id: "2", title: "Build crater warehouse", status: "in_progress" }],
    }),
  ];
}

test.describe("graph view", () => {
  test("switches from board to a left-to-right dependency graph", async ({ page }) => {
    const api = mockApi(sampleTickets());
    await api.install(page);
    await page.goto("/");

    await expect(page.getByTestId("board")).toBeVisible();
    await page.getByTestId("view-graph").check();
    const graph = page.getByTestId("graph");
    await expect(graph).toBeVisible();
    await expect(page.getByTestId("board")).toBeHidden();
    await expect(graph.getByTestId("graph-node")).toHaveCount(5);
    await expect(graph.getByTestId("graph-stage-backlog")).toBeVisible();
    await expect(graph.getByTestId("graph-stage-done")).toBeVisible();

    // Solid blocker edges (dependency -> dependent) plus dashed child -> epic lines.
    await expect(graph.locator('[data-testid="graph-edge"][data-kind="blocker"]')).toHaveCount(2);
    await expect(graph.locator('[data-testid="graph-edge"][data-kind="epic"]')).toHaveCount(4);
    const blocker = graph.locator('[data-testid="graph-edge"][data-kind="blocker"][data-from="2"][data-to="4"]');
    await expect(blocker).toHaveCount(1);
    await expect(graph.locator('[data-testid="graph-edge"][data-kind="epic"][data-from="2"][data-to="1"]')).toHaveCount(1);

    // Lifecycle x order: open/backlog left of in-progress left of done.
    const x = async (id) =>
      (await graph.locator(`[data-testid="graph-node"][data-ticket-id="${id}"]`).boundingBox()).x;
    expect(await x("4")).toBeLessThan(await x("2"));
    expect(await x("2")).toBeLessThan(await x("5"));
    expect(await x("5")).toBeLessThan(await x("3"));

    await page.getByTestId("view-board").check();
    await expect(page.getByTestId("board")).toBeVisible();
    await expect(graph).toBeHidden();
  });

  test("toggles epics off: hides epic nodes and child -> epic lines, keeps blockers", async ({ page }) => {
    const api = mockApi(sampleTickets());
    await api.install(page);
    await page.goto("/");
    await page.getByTestId("view-graph").check();
    const graph = page.getByTestId("graph");

    await expect(graph.getByTestId("graph-node")).toHaveCount(5);
    await expect(graph.locator('[data-testid="graph-edge"][data-kind="epic"]')).toHaveCount(4);
    const toggle = graph.getByTestId("graph-show-epics");
    await expect(toggle).toBeChecked();
    await toggle.uncheck();

    await expect(graph.getByTestId("graph-node")).toHaveCount(4);
    await expect(graph.locator('[data-testid="graph-node"][data-ticket-id="1"]')).toHaveCount(0);
    await expect(graph.locator('[data-testid="graph-edge"][data-kind="epic"]')).toHaveCount(0);
    await expect(graph.locator('[data-testid="graph-edge"][data-kind="blocker"]')).toHaveCount(2);

    await toggle.check();
    await expect(graph.getByTestId("graph-node")).toHaveCount(5);
    await expect(graph.locator('[data-testid="graph-edge"][data-kind="epic"]')).toHaveCount(4);
  });

  test("opens a ticket drawer from a graph node", async ({ page }) => {
    const api = mockApi(sampleTickets());
    await api.install(page);
    await page.goto("/");
    await page.getByTestId("view-graph").check();
    await page
      .locator('[data-testid="graph-node"][data-ticket-id="2"] [data-testid="ticket-card"]')
      .click();
    const drawer = page.getByTestId("ticket-drawer");
    await expect(drawer).toBeVisible();
    await expect(drawer).toContainText("#2");
    await expect(drawer).toContainText("Build crater warehouse");
  });
});
