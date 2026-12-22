import { test, expect } from "../../../dev-tools/browser/fixture.mjs";
import { mockApi, ticket } from "./helpers.mjs";

const ISO = "2026-01-01T00:00:00.000Z";

test.describe("agents panel", () => {
  test("sits left of Inbox, lists live agents and opens their transcript", async ({ page }) => {
    const api = mockApi([ticket({ id: "1", title: "Lunar cheese warehouse" })], {
      agents: [
        {
          id: "t1-97c85c7b062f3c97",
          ticket: "1",
          title: "Lunar cheese warehouse",
          ticket_status: "in_progress",
          state: "working",
          since: ISO,
          harness: "pi",
          model: "rooter/auto",
          pool: "lead",
          note: "mapping the tastiest craters",
          last_event_at: ISO,
          last_tool: "bash",
        },
      ],
      transcripts: {
        "t1-97c85c7b062f3c97": [
          { pos: 1, at: ISO, kind: "user", text: "You are the lead" },
          { pos: 2, at: ISO, kind: "assistant", text: "Building the crater warehouse" },
          {
            pos: 3,
            at: ISO,
            kind: "turn_stats",
            stats: {
              models: ["Muse-Glimmer-1.5-30B-EXL3-3.5bpw"],
              backends: ["strata"],
              decode_rate: 141.176,
              ttft_ms: 6448,
              tokens: 216,
              cache_hit_percent: 82.18,
              duration_ms: 7922,
              prompt_tokens: 12529,
            },
          },
        ],
      },
    });
    await api.install(page);
    await page.goto("/");

    const agentsBtn = page.getByTestId("agents-button");
    const inboxBtn = page.getByTestId("inbox-button");
    await expect(agentsBtn).toBeVisible();
    await expect(inboxBtn).toBeVisible();
    const agentsBox = await agentsBtn.boundingBox();
    const inboxBox = await inboxBtn.boundingBox();
    expect(agentsBox.x).toBeLessThan(inboxBox.x);
    await expect(page.getByTestId("agents-count")).toHaveText("1");

    await agentsBtn.click();
    const panel = page.getByTestId("agents");
    await expect(panel).toBeVisible();
    const row = panel.getByTestId("agent-row");
    await expect(row).toHaveCount(1);
    await expect(row).toHaveAttribute("data-agent", "t1-97c85c7b062f3c97");
    await expect(row.getByTestId("agent-row-state")).toHaveText("Working");
    await expect(row.getByTestId("agent-row-ticket")).toContainText("#1 · Lunar cheese warehouse");
    await expect(row.getByTestId("agent-row-note")).toContainText("mapping the tastiest craters");
    await expect(row).toContainText("lead · pi · rooter/auto");

    await row.click();
    await expect(panel.getByTestId("agent-detail-id")).toHaveText("t1-97c85c7b062f3c97");
    await expect(panel.getByTestId("agent-detail-state")).toHaveText("Working");
    await expect(panel.getByTestId("transcript-entry")).toHaveCount(2);
    await expect(panel.getByTestId("transcript-entry").nth(1)).toContainText("Building the crater warehouse");
    const stats = panel.getByTestId("transcript-turn-stats");
    await expect(stats).toContainText("Muse-Glimmer-1.5-30B-EXL3-3.5bpw");
    await expect(stats).toContainText("via strata");
    await expect(stats).toContainText("141 tok/s");
    await expect(stats).toContainText("TTFT 6.4s");
    await expect(stats).toContainText("216 tok");
    await expect(stats).toContainText("cache 82%");

    await panel.getByTestId("agent-open-ticket").click();
    await expect(panel).toBeHidden();
    await expect(page.getByTestId("ticket-drawer")).toBeVisible();
    await expect(page.getByTestId("ticket-drawer")).toContainText("#1");
  });

  test("auto-follows a live transcript as new entries arrive", async ({ page }) => {
    const suffix = "x".repeat(1500);
    const entries = Array.from({ length: 25 }, (_, i) => ({
      pos: i + 1,
      at: ISO,
      kind: i % 2 ? "assistant" : "user",
      text: `entry ${i + 1} ${suffix}`,
    }));
    const api = mockApi([ticket({ id: "1", title: "Live agent" })], {
      agents: [
        {
          id: "t1-live",
          ticket: "1",
          title: "Live agent",
          state: "refining",
          since: ISO,
          harness: "pi",
          pool: "dev",
        },
      ],
      transcripts: { "t1-live": entries },
    });
    await api.install(page);
    await page.goto("/");
    await page.getByTestId("agents-button").click();
    await page.getByTestId("agent-row").click();
    const scroll = page.locator(".agents__scroll");
    await expect(page.getByTestId("transcript-entry")).toHaveCount(25);
    await expect.poll(() => scroll.evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight)).toBeLessThan(40);

    // Status metadata changing must update in place without replacing the
    // transcript scroll container (which would reset scrollTop to the top).
    api.setAgents([
      {
        id: "t1-live",
        ticket: "1",
        title: "Live agent",
        state: "working",
        since: ISO,
        harness: "pi",
        pool: "dev",
        note: "updated while following",
        last_event_at: ISO,
        last_tool: "bash",
      },
    ]);
    await expect(page.getByTestId("agent-detail-note")).toContainText("updated while following", { timeout: 5000 });
    await expect.poll(() => scroll.evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight)).toBeLessThan(40);

    api.state.transcripts["t1-live"].push({
      pos: 26,
      at: ISO,
      kind: "assistant",
      text: "fresh entry after follow",
    });
    await expect(page.getByTestId("transcript-entry")).toHaveCount(26, { timeout: 5000 });
    await expect(page.getByTestId("transcript-entry").nth(25)).toContainText("fresh entry after follow");
    await expect.poll(() => scroll.evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight)).toBeLessThan(40);
  });

  test("labels a parked lead by its workflow stage, not Waiting Merge", async ({ page }) => {
    const api = mockApi(
      [
        ticket({
          id: "1",
          title: "Epic in progress",
          status: "in_progress",
          workflow: { kind: "epic", role: "lead", stage: "lead_working" },
        }),
        ticket({
          id: "2",
          title: "Task awaiting merge",
          status: "in_progress",
          workflow: { kind: "task", role: "dev", stage: "approved" },
        }),
      ],
      {
        agents: [
          {
            id: "t1-lead",
            ticket: "1",
            title: "Epic in progress",
            state: "waiting_merge",
            since: ISO,
            harness: "pi",
            pool: "lead",
          },
          {
            id: "t2-dev",
            ticket: "2",
            title: "Task awaiting merge",
            state: "waiting_merge",
            since: ISO,
            harness: "pi",
            pool: "dev",
          },
        ],
      },
    );
    await api.install(page);
    await page.goto("/");
    await page.getByTestId("agents-button").click();
    await expect(
      page.locator('[data-testid="agent-row"][data-agent="t1-lead"]').getByTestId("agent-row-state"),
    ).toHaveText("Waiting");
    await expect(
      page.locator('[data-testid="agent-row"][data-agent="t2-dev"]').getByTestId("agent-row-state"),
    ).toHaveText("Waiting to merge");
    await page.locator('[data-testid="agent-row"][data-agent="t1-lead"]').click();
    await expect(page.getByTestId("agent-detail-state")).toHaveText("Waiting");
  });

  test("shows an empty state when nobody is awake", async ({ page }) => {
    const api = mockApi([ticket({ id: "1" })]);
    await api.install(page);
    await page.goto("/");
    await expect(page.getByTestId("agents-count")).toBeHidden();
    await page.getByTestId("agents-button").click();
    await expect(page.getByTestId("agents-empty")).toContainText("No live agents");
    await page.getByTestId("agents-close").click();
    await expect(page.getByTestId("agents")).toBeHidden();
  });
});
