import { test, expect } from "../../../dev-tools/browser/fixture.mjs";
import { mockApi, ticket } from "./helpers.mjs";

const STAMP = "2026-01-01T00:00:00.000Z";
const card = (page, id) => page.locator(`[data-testid="ticket-card"][data-ticket-id="${id}"]`);

// Stops the page's clock and moves it on a little at a time, so nothing
// polls between the page showing what was waited for and what comes next.
async function stepUntil(page, shown) {
  await page.clock.pauseAt(Date.now() + 1000);
  await expect
    .poll(
      async () => {
        await page.clock.runFor(100);
        return shown();
      },
      { intervals: [20] },
    )
    .toBe(true);
}

const AGENT = "t1-ac25e425bc3dad4a";
const entry = (pos, text) => ({ pos, kind: "assistant", text, at: STAMP });

test.describe("keeping up to date", () => {
  test("cancelling the token settings leaves updates running", async ({ page }) => {
    const api = mockApi([ticket({ id: "1", title: "Old title" })]);
    await page.clock.install();
    await api.install(page);
    await page.goto("/");
    await expect(card(page, "1")).toContainText("Old title");
    await page.getByTestId("settings").click();
    await page.getByTestId("token-cancel").click();
    api.tickets[0].title = "New title";
    await page.clock.runFor(3500);
    await expect(card(page, "1")).toContainText("New title");
  });

  test("cancelling a refused token recovers by itself, without asking again", async ({ page }) => {
    const api = mockApi([ticket({ id: "1", title: "Private" })]);
    let refuse = true;
    await page.clock.install();
    await api.install(page);
    await page.route("**/v1/**", (route) =>
      refuse ? route.fulfill({ status: 401, contentType: "application/json", body: '{"error":"unauthorized"}' }) : route.fallback(),
    );
    await page.goto("/");
    const dialog = page.getByTestId("token-dialog");
    await dialog.getByTestId("token-cancel").click();
    await expect(page.getByTestId("error-message")).toContainText("Not authenticated");
    const polled = page.waitForResponse((res) => res.url().endsWith("/v1/tickets") && res.status() === 401);
    await page.clock.runFor(3500);
    await polled;
    await expect(dialog).toHaveCount(0);

    await page.getByTestId("retry").click();
    await expect(dialog).toBeVisible();
    await dialog.getByTestId("token-cancel").click();
    refuse = false;
    await page.clock.runFor(3500);
    await expect(card(page, "1")).toContainText("Private");
  });

  test("one request that hangs holds up nothing else, and is given up on", async ({ page }) => {
    const api = mockApi([ticket({ id: "1", title: "Old title" })]);
    await page.clock.install();
    await api.install(page);
    const inbox = api.hold("GET", "/v1/inbox");
    await page.goto("/");
    await inbox.arrived;
    await expect(card(page, "1")).toContainText("Old title");
    api.tickets[0].title = "New title";
    await page.clock.runFor(3500);
    await expect(card(page, "1")).toContainText("New title");
    expect(api.count("GET", "/v1/inbox")).toBe(1);

    await page.clock.runFor(25_000);
    await expect.poll(() => api.count("GET", "/v1/inbox")).toBeGreaterThan(1);
    inbox.release();
  });

  test("a list that hangs says so and is asked for again", async ({ page }) => {
    const api = mockApi([ticket({ id: "1", title: "Here" })]);
    await page.clock.install();
    await api.install(page);
    const list = api.hold("GET", "/v1/tickets");
    await page.goto("/");
    await list.arrived;
    await page.clock.runFor(20_500);
    await expect(page.getByTestId("error-message")).toHaveText("The daemon didn't answer in time.");
    list.release();
    await page.clock.runFor(3500);
    await expect(card(page, "1")).toContainText("Here");
  });

  test("a change that times out may still have been made", async ({ page }) => {
    const api = mockApi([ticket({ id: "1" })]);
    await page.clock.install();
    await api.install(page);
    await page.goto("/");
    await card(page, "1").click();
    const comment = api.hold("POST", "/v1/tickets/1/comments");
    await page.getByTestId("comment-input").fill("hello");
    await page.getByTestId("comment-submit").click();
    await comment.arrived;
    await page.clock.runFor(20_500);
    await expect(page.getByTestId("comment-error")).toContainText("may still have gone through");
    await expect(page.getByTestId("comment-input")).toHaveValue("hello");
    comment.release();
  });

  test("a session's last messages show after it ends", async ({ page }) => {
    const run = { agent: AGENT, role: "dev", state: "working", started: STAMP };
    const api = mockApi([ticket({ id: "1", harnesses: [run] })], { transcripts: { [AGENT]: [entry(1, "starting")] } });
    await page.clock.install();
    await api.install(page);
    await page.goto("/");
    await card(page, "1").click();
    await page.getByTestId("tab-session").click();
    const entries = page.getByTestId("transcript-entry");
    await expect(entries).toHaveCount(1);

    api.tickets[0].harnesses = [{ ...run, state: "done", ended: STAMP }];
    await stepUntil(page, () => page.getByTestId("session-header").getByText("ended").isVisible());
    api.addEntries(AGENT, [entry(2, "all done")]);
    await page.clock.runFor(2500);
    await expect(entries).toHaveCount(2);
    await expect(entries.nth(1)).toContainText("all done");

    // Once nothing more comes, it stops asking.
    await page.clock.runFor(5000);
    const asked = api.count("GET", "/v1/transcript/");
    await page.clock.runFor(10_000);
    expect(api.count("GET", "/v1/transcript/")).toBeLessThanOrEqual(asked + 1);
  });

  test("an agent that leaves the list shows its last messages too", async ({ page }) => {
    const api = mockApi([], {
      agents: [{ id: AGENT, ticket: "1", state: "working", pool: "normal", harness: "claude-code" }],
      transcripts: { [AGENT]: [entry(1, "starting")] },
    });
    await page.clock.install();
    await api.install(page);
    await page.goto("/");
    await page.getByTestId("agents-button").click();
    await page.getByTestId("agent-row").click();
    await expect(page.getByTestId("transcript-entry")).toHaveCount(1);
    api.setAgents([]);
    await stepUntil(page, () => page.getByTestId("agent-ended").isVisible());
    api.addEntries(AGENT, [entry(2, "all done")]);
    await page.clock.runFor(2500);
    await expect(page.getByTestId("transcript-entry")).toHaveCount(2);
  });
});
