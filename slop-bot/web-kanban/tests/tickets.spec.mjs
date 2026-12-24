import { test, expect } from "../../../dev-tools/browser/fixture.mjs";
import { mockApi, ticket, comment, REPO } from "./helpers.mjs";

const card = (page, id) => page.locator(`[data-testid="ticket-card"][data-ticket-id="${id}"]`);

// jscpd:ignore-start -- Playwright dialog tests share setup/assert idioms; each covers a distinct flow.

const reviewing = (head) => ticket({ id: "5", status: "in_progress", workflow: { kind: "task", stage: "reviewing", prs: [{ id: "pr-1", head }] } });

test.describe("ticket dialogs and drawer", () => {
  test("creates a ticket from the dialog and validates the title", async ({ page }) => {
    const api = mockApi([ticket({ id: "1", title: "Existing ticket" })]);
    await api.install(page);
    await page.goto("/");
    await expect(card(page, "1")).toBeVisible();

    await page.getByTestId("new-ticket").click();
    const dialog = page.getByTestId("create-ticket-dialog");
    await expect(dialog).toBeVisible();

    await dialog.getByTestId("form-submit").click();
    await expect(dialog.getByTestId("form-error")).toHaveText("Title is required");
    expect(api.count("CreateTicket")).toBe(0);

    await dialog.getByTestId("form-title").fill("New widget");
    await dialog.getByTestId("form-body").fill("Build a widget");
    await dialog.getByTestId("form-repos").fill("lowaa/one, lowaa/two");
    await dialog.getByTestId("form-kind").selectOption("epic");
    await dialog.getByTestId("form-parent").fill("1");
    await dialog.getByTestId("form-assign").check();
    await dialog.getByTestId("form-submit").click();

    await expect(dialog).toBeHidden();
    const post = api.last("CreateTicket");
    expect(post.body).toEqual({
      title: "New widget",
      body: "Build a widget",
      repos: ["lowaa/one", "lowaa/two"],
      assign: true,
      kind: "epic",
      parent: "1",
    });
    const created = card(page, "2");
    await expect(created).toBeVisible();
    await expect(created).toContainText("New widget");
    await expect(page.getByTestId("column-backlog")).toContainText("New widget");
  });

  test("edits title, body, repos and flags, sending only what changed", async ({ page }) => {
    const api = mockApi([
      ticket({
        id: "2",
        title: "Board task",
        body: "Old body",
        status: "in_progress",
        repos: [REPO],
        workflow: { kind: "task", role: "dev", stage: "dev_working" },
      }),
    ]);
    await api.install(page);
    await page.goto("/");

    await card(page, "2").click();
    const drawer = page.getByTestId("ticket-drawer");
    await expect(drawer).toBeVisible();
    await expect(drawer.getByTestId("drawer-title")).toHaveText("Board task");

    await drawer.getByTestId("ticket-edit").click();
    const dialog = page.getByTestId("edit-ticket-dialog");
    await expect(dialog).toBeVisible();
    await expect(dialog.getByTestId("form-title")).toHaveValue("Board task");
    await expect(dialog.getByTestId("form-body")).toHaveValue("Old body");
    await expect(dialog.getByTestId("form-status")).toHaveValue("in_progress");

    await dialog.getByTestId("form-title").fill("Renamed task");
    await dialog.getByTestId("form-body").fill("New body");
    await dialog.getByTestId("form-repos").fill("lowaa/a, lowaa/b");
    await dialog.getByTestId("form-status").selectOption("done");
    await dialog.getByTestId("form-auto-merge").check();
    await dialog.getByTestId("form-urgent").check();
    await expect(dialog.getByTestId("form-urgent-reason")).toBeVisible();
    await dialog.getByTestId("form-urgent-reason").fill("Customer is waiting");
    await dialog.getByTestId("form-submit").click();

    await expect(dialog).toBeHidden();
    expect(api.count("UpdateTicket", "2")).toBe(1);
    expect(api.last("UpdateTicket", "2").body).toEqual({
      id: "2",
      title: "Renamed task",
      body: "New body",
      repos: { repos: ["lowaa/a", "lowaa/b"] },
      status: "done",
      auto_merge: true,
      urgent: true,
      urgent_reason: "Customer is waiting",
    });
    await expect(card(page, "2").getByTestId("ticket-title")).toHaveText("Renamed task");
    await expect(drawer.getByTestId("drawer-title")).toHaveText("Renamed task");
    await expect(drawer.getByTestId("drawer-body")).toHaveText("New body");
    await expect(drawer.getByTestId("drawer-status")).toHaveText("Done");
  });

  test("shows the ticket number before the title on a board card", async ({ page }) => {
    const api = mockApi([ticket({ id: "12", title: "Numbered card" })]);
    await api.install(page);
    await page.goto("/");
    const item = card(page, "12");
    const num = item.getByTestId("card-id");
    await expect(num).toHaveText("#12");
    const numberBox = await num.boundingBox();
    const titleBox = await item.getByTestId("ticket-title").boundingBox();
    expect(numberBox.x).toBeLessThan(titleBox.x);
  });

  test("lazily loads each role's session with a bold break header", async ({ page }) => {
    const stamp = "2026-01-01T00:00:00.000Z";
    const devTranscript = [
      { pos: 1, at: stamp, kind: "user", text: "Please do the thing" },
      { pos: 2, at: stamp, kind: "assistant", text: "Implemented it" },
    ];
    const reviewTranscript = [
      { pos: 1, at: stamp, kind: "thinking", text: "Weighing the options" },
      { pos: 2, at: stamp, kind: "assistant", text: "Here is **the plan**" },
      { pos: 3, at: stamp, kind: "tool_call", tool: "bash", text: "ls -la" },
      { pos: 4, at: stamp, kind: "tool_result", tool: "bash", text: "README.md" },
      { pos: 5, at: stamp, kind: "tool_call", tool: "team_room", text: '{"action":"pulse"}' },
      { pos: 6, at: stamp, kind: "tool_result", tool: "team_room", text: "Team pulse (machine-wide)" },
    ];
    const api = mockApi(
      [
        ticket({
          id: "1",
          comments: [comment("c1", { kind: "user" }, "A comment")],
          harnesses: [
            { agent: "a1", role: "dev", state: "done", started: stamp, ended: stamp },
            { agent: "a2", role: "review", state: "working", started: stamp },
          ],
        }),
      ],
      { transcripts: { a1: devTranscript, a2: reviewTranscript } },
    );
    await api.install(page);
    await page.goto("/");

    await card(page, "1").click();
    const drawer = page.getByTestId("ticket-drawer");
    await expect(drawer.getByTestId("tab-comments")).toHaveAttribute("aria-selected", "true");
    await expect(drawer.getByTestId("comment-list")).toBeVisible();
    expect(api.count("StreamTranscript", "a1")).toBe(0);
    expect(api.count("StreamTranscript", "a2")).toBe(0);

    await drawer.getByTestId("tab-session").click();
    const blocks = drawer.getByTestId("session-block");
    await expect(blocks).toHaveCount(2);
    await expect(blocks.nth(0).getByTestId("session-header")).toContainText("DEV");
    await expect(blocks.nth(1).getByTestId("session-header")).toContainText("REVIEW");
    await expect(blocks.nth(0)).not.toHaveAttribute("open", "");
    await expect(blocks.nth(1)).toHaveAttribute("open", "");
    expect(api.count("StreamTranscript", "a2")).toBeGreaterThan(0);
    expect(api.count("StreamTranscript", "a1")).toBe(0);
    await expect(drawer.getByTestId("comment-form")).toBeHidden();
    await expect(blocks.nth(1).locator("strong")).toHaveText("the plan");

    // Thinking and tool traffic starts unfolded, including team_room calls.
    const thinking = blocks.nth(1).getByTestId("transcript-thinking");
    await expect(thinking).toHaveAttribute("open", "");
    await expect(thinking.locator(".tx-fold__thinking")).toHaveText("Weighing the options");
    await thinking.locator("summary").click();
    await expect(thinking).not.toHaveAttribute("open", "");
    await thinking.locator("summary").click();
    await expect(thinking).toHaveAttribute("open", "");

    const tool = blocks.nth(1).getByTestId("transcript-tool-call").first();
    await expect(tool).toHaveAttribute("open", "");
    await expect(tool.locator("pre")).toHaveText("ls -la");
    const teamRoom = blocks.nth(1).locator('[data-testid="transcript-tool-call"][data-tool="team_room"]');
    await expect(teamRoom).toHaveAttribute("open", "");
    await expect(teamRoom.locator("pre")).toContainText('"action":"pulse"');
    await expect(blocks.nth(1).getByTestId("transcript-tool-result").first().locator("pre")).toHaveText("README.md");

    await blocks.nth(0).getByTestId("session-header").click();
    await expect(blocks.nth(0)).toHaveAttribute("open", "");
    await expect.poll(() => api.count("StreamTranscript", "a1")).toBeGreaterThan(0);
    await expect(blocks.nth(0).getByTestId("transcript-entry").first()).toContainText("Please do the thing");

    await drawer.getByTestId("tab-comments").click();
    await expect(drawer.getByTestId("comment-list")).toBeVisible();
    await expect(drawer.getByTestId("comment-form")).toBeVisible();
  });

  test("session scroll follows new entries only while at the bottom", async ({ page }) => {
    await page.clock.install();
    const stamp = "2026-01-01T00:00:00.000Z";
    const entries = Array.from({ length: 30 }, (_, i) => ({
      pos: i + 1,
      at: stamp,
      kind: "assistant",
      text: `entry ${i + 1}`,
    }));
    const api = mockApi(
      [ticket({ id: "1", harnesses: [{ agent: "a1", role: "dev", state: "working", started: stamp }] })],
      { transcripts: { a1: entries } },
    );
    await api.install(page);
    await page.goto("/");
    await card(page, "1").click();
    const drawer = page.getByTestId("ticket-drawer");
    await drawer.getByTestId("tab-session").click();
    await expect(drawer.getByTestId("transcript-entry")).toHaveCount(30);

    const body = drawer.locator(".drawer__body");
    const atBottom = () =>
      body.evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight <= 32);
    await expect.poll(atBottom).toBe(true);

    await body.evaluate((el) => {
      el.scrollTop = 0;
      el.dispatchEvent(new Event("scroll"));
    });
    api.addEntries("a1", [{ pos: 31, at: stamp, kind: "assistant", text: "entry 31" }]);
    await page.clock.fastForward(2050);
    await expect(drawer.getByTestId("transcript-entry")).toHaveCount(31);
    expect(await body.evaluate((el) => el.scrollTop)).toBeLessThan(50);

    await body.evaluate((el) => {
      el.scrollTop = el.scrollHeight;
      el.dispatchEvent(new Event("scroll"));
    });
    api.addEntries("a1", [{ pos: 32, at: stamp, kind: "assistant", text: "entry 32" }]);
    await page.clock.fastForward(2050);
    await expect(drawer.getByTestId("transcript-entry")).toHaveCount(32);
    await expect.poll(atBottom).toBe(true);
  });

  test("pastes/drops an image into a comment and renders it", async ({ page }) => {
    const api = mockApi([ticket({ id: "1", title: "Image ticket" })]);
    await api.install(page);
    await page.goto("/");
    await card(page, "1").click();
    const drawer = page.getByTestId("ticket-drawer");
    const input = drawer.getByTestId("comment-input");
    await input.evaluate((el) => {
      const data = new DataTransfer();
      data.items.add(new File(["png"], "screen.png", { type: "image/png" }));
      el.dispatchEvent(new DragEvent("drop", { dataTransfer: data, bubbles: true, cancelable: true }));
    });
    await expect(input).toHaveValue("![screen.png](/v1/attachments/a1b2c3d4e5f60718.png)");
    expect(api.last("UploadAttachment").body.content_type).toBe("image/png");
    await drawer.getByTestId("comment-submit").click();
    await expect(drawer.locator('[data-testid="comment"] img')).toHaveAttribute(
      "src",
      "/v1/attachments/a1b2c3d4e5f60718.png",
    );
  });

  test("renders markdown in ticket bodies and comments safely", async ({ page }) => {
    const body = [
      "Static page for `slop-hello`.",
      "Soft",
      "wrap line.",
      "",
      "## Scope",
      "",
      "- **bold** item with `inline code`",
      "- [safe link](https://example.test/docs)",
      "- [bad link](javascript:alert(1))",
      "",
      "```js",
      "const answer = 42;",
      "```",
      "",
      "<script>window.__pwned = true</script>",
      "<img src=x onerror=\"window.__pwned = true\">",
    ].join("\n");
    const api = mockApi([
      ticket({
        id: "2",
        title: "Markdown ticket",
        body,
        comments: [comment("c1", { kind: "user" }, "A **bold** comment with `code`")],
      }),
    ]);
    await api.install(page);
    await page.goto("/");

    await card(page, "2").click();
    const drawer = page.getByTestId("ticket-drawer");
    const bodyEl = drawer.getByTestId("drawer-body");
    await expect(bodyEl.locator("h2")).toHaveText("Scope");
    expect(await bodyEl.locator("li").first().evaluate((el) => getComputedStyle(el).whiteSpace)).toBe("normal");
    await expect(bodyEl.locator("strong")).toHaveText("bold");
    await expect(bodyEl.locator("li")).toHaveCount(3);
    await expect(bodyEl.locator("li code")).toHaveText("inline code");
    await expect(bodyEl.locator("p", { hasText: "Soft wrap line." })).toHaveCount(1);
    await expect(bodyEl.locator("br")).toHaveCount(0);
    await expect(bodyEl.locator("pre code")).toContainText("const answer = 42;");
    const safe = bodyEl.locator("a", { hasText: "safe link" });
    await expect(safe).toHaveAttribute("href", "https://example.test/docs");
    await expect(safe).toHaveAttribute("target", "_blank");
    await expect(safe).toHaveAttribute("rel", "noopener noreferrer");
    const bad = bodyEl.locator("a", { hasText: "bad link" });
    await expect(bad).not.toHaveAttribute("href", /javascript/i);
    await expect(bodyEl.locator("script")).toHaveCount(0);
    await expect(bodyEl.locator("img")).toHaveCount(0);
    expect(await page.evaluate(() => window.__pwned)).toBeUndefined();
    await expect(drawer.getByTestId("comment-body").locator("strong")).toHaveText("bold");
    await expect(drawer.getByTestId("comment-body").locator("code")).toHaveText("code");
  });

  test("closes the edit dialog without a request when nothing changed", async ({ page }) => {
    const api = mockApi([ticket({ id: "2", title: "Untouched" })]);
    await api.install(page);
    await page.goto("/");

    await card(page, "2").click();
    await page.getByTestId("ticket-drawer").getByTestId("ticket-edit").click();
    const dialog = page.getByTestId("edit-ticket-dialog");
    await expect(dialog).toBeVisible();
    await dialog.getByTestId("form-submit").click();
    await expect(dialog).toBeHidden();
    expect(api.count("UpdateTicket", "2")).toBe(0);
  });

  test("deletes a ticket only after confirmation", async ({ page }) => {
    const api = mockApi([
      ticket({ id: "1", title: "Keep me" }),
      ticket({ id: "2", title: "Delete me" }),
    ]);
    await api.install(page);
    await page.goto("/");

    await card(page, "2").click();
    const drawer = page.getByTestId("ticket-drawer");
    await expect(drawer).toBeVisible();

    await drawer.getByTestId("ticket-delete").click();
    const confirm = page.getByTestId("confirm-dialog");
    await expect(confirm).toBeVisible();
    await expect(confirm.getByTestId("confirm-message")).toContainText("Delete ticket #2");
    await confirm.getByTestId("confirm-cancel").click();
    await expect(confirm).toHaveCount(0);
    await expect(drawer).toBeVisible();
    expect(api.count("DeleteTicket", "2")).toBe(0);

    await drawer.getByTestId("ticket-delete").click();
    await page.getByTestId("confirm-dialog").getByTestId("confirm-accept").click();
    await expect(drawer).toBeHidden();
    await expect(card(page, "2")).toHaveCount(0);
    await expect(card(page, "1")).toBeVisible();
    expect(api.count("DeleteTicket", "2")).toBe(1);
  });

  test("explains a safe deletion refusal and links to the Settings page", async ({ page }) => {
    const api = mockApi([ticket({ id: "2", title: "Waited on" }), ticket({ id: "3", title: "Plain" })]);
    const waitedOn = { code: "failed_precondition", reason: "ticket_waited_on", message: "tickets: other tickets wait on this one: 5 waits on 2" };
    api.refuse("DeleteTicket", waitedOn, "2");
    api.refuse("DeleteTicket", { code: "permission_denied", reason: "ticket_user_only", message: "only the user may do this" }, "3");
    await api.install(page);
    await page.goto("/");

    await card(page, "2").click();
    await page.getByTestId("ticket-drawer").getByTestId("ticket-delete").click();
    await page.getByTestId("confirm-dialog").getByTestId("confirm-accept").click();
    const banner = page.getByTestId("banner");
    await expect(banner.getByTestId("banner-text")).toContainText("Couldn't delete ticket #2: tickets: other tickets wait on this one: 5 waits on 2");
    const link = banner.getByTestId("banner-link");
    await expect(link).toHaveText("Open Settings");
    expect(new URL(await link.evaluate((a) => a.href)).search).toBe("?view=settings");
    await expect(card(page, "2")).toBeVisible();

    // Other refusals have nothing to change on Settings.
    await page.getByTestId("ticket-drawer").getByTestId("drawer-close").click();
    await card(page, "3").click();
    await page.getByTestId("ticket-drawer").getByTestId("ticket-delete").click();
    await page.getByTestId("confirm-dialog").getByTestId("confirm-accept").click();
    await expect(banner.getByTestId("banner-text")).toContainText("Couldn't delete ticket #3");
    await expect(link).toBeHidden();
  });

  test("says a GitHub issue stays when only slop-bot's copy is deleted", async ({ page }) => {
    const note = "Deleted slop-bot's copy of o/r#2 only: the issue stays on GitHub.";
    const api = mockApi([ticket({ id: "2", title: "An issue" })], { deleteNotes: { 2: note } });
    await api.install(page);
    await page.goto("/");

    await card(page, "2").click();
    await page.getByTestId("ticket-drawer").getByTestId("ticket-delete").click();
    await page.getByTestId("confirm-dialog").getByTestId("confirm-accept").click();
    await expect(page.getByTestId("banner-text")).toHaveText(note);
    await expect(page.getByTestId("banner-link")).toBeHidden();
    await expect(card(page, "2")).toBeHidden();
  });

  test("deletes from the edit dialog and closes it", async ({ page }) => {
    const api = mockApi([
      ticket({ id: "1", title: "Keep me" }),
      ticket({ id: "2", title: "Delete me" }),
    ]);
    await api.install(page);
    await page.goto("/");

    await card(page, "2").click();
    await page.getByTestId("ticket-drawer").getByTestId("ticket-edit").click();
    const dialog = page.getByTestId("edit-ticket-dialog");
    await expect(dialog).toBeVisible();
    await dialog.getByTestId("form-delete").click();
    const confirm = page.getByTestId("confirm-dialog");
    await expect(confirm).toBeVisible();
    await confirm.getByTestId("confirm-accept").click();

    await expect(dialog).toHaveCount(0);
    await expect(page.getByTestId("ticket-drawer")).toBeHidden();
    await expect(card(page, "2")).toHaveCount(0);
    await expect(card(page, "1")).toBeVisible();
    expect(api.count("DeleteTicket", "2")).toBe(1);
  });

  test("adds a comment and keeps a half-typed draft across a poll refresh", async ({ page }) => {
    await page.clock.install();
    const api = mockApi([
      ticket({
        id: "2",
        title: "Has comments",
        comments: [comment("c1", { kind: "agent", agent: "dev-2" }, "First comment")],
      }),
    ]);
    await api.install(page);
    await page.goto("/");

    await card(page, "2").click();
    const drawer = page.getByTestId("ticket-drawer");
    await expect(drawer).toBeVisible();
    await expect(drawer.getByTestId("comment")).toHaveCount(1);
    await expect(drawer.getByTestId("comment").first()).toContainText("First comment");
    await expect(drawer.getByTestId("comment").first()).toContainText("dev-2");
    await expect(drawer.getByTestId("comment-submit")).toBeDisabled();

    await drawer.getByTestId("comment-input").fill("A draft comment");
    await expect(drawer.getByTestId("comment-submit")).toBeEnabled();

    // A poll tick refreshes the list and the selected ticket; the draft stays.
    const detailBefore = api.count("GetTicket", "2");
    await page.clock.fastForward(3050);
    await expect.poll(() => api.count("GetTicket", "2")).toBeGreaterThan(detailBefore);
    await expect(drawer.getByTestId("comment-input")).toHaveValue("A draft comment");
    await expect(drawer).toBeVisible();
    await expect(card(page, "2").getByTestId("card-comments")).toContainText("1");

    await drawer.getByTestId("comment-submit").click();
    await expect.poll(() => api.count("CommentOnTicket", "2")).toBe(1);
    expect(api.last("CommentOnTicket", "2").body).toEqual({ id: "2", body: "A draft comment" });
    await expect(drawer.getByTestId("comment")).toHaveCount(2);
    await expect(drawer.getByTestId("comment").last()).toContainText("A draft comment");
    await expect(drawer.getByTestId("comment-input")).toHaveValue("");
    await expect(card(page, "2").getByTestId("card-comments")).toContainText("2");
  });

  test("offers human decisions in review and sends the shown commits on approval", async ({ page }) => {
    const api = mockApi([
      ticket({
        id: "4",
        title: "Epic ready for review",
        status: "in_progress",
        workflow: { kind: "epic", role: "lead", stage: "in_review" },
      }),
      ticket({
        id: "5",
        title: "Task reviewing",
        status: "in_progress",
        workflow: {
          kind: "task",
          role: "review",
          stage: "reviewing",
          prs: [{ id: "pr-1", head: "h1" }],
        },
      }),
    ]);
    await api.install(page);
    await page.goto("/");

    await card(page, "4").click();
    const drawer = page.getByTestId("ticket-drawer");
    await expect(drawer.getByTestId("review-decision")).toBeVisible();
    await drawer.getByTestId("comment-input").fill("Split the API work");
    await drawer.getByTestId("review-request-changes").click();
    await expect.poll(() => api.count("ReviewDecision", "4")).toBe(1);
    expect(api.last("ReviewDecision", "4").body).toEqual({
      id: "4",
      action: "request-changes",
      comment: "Split the API work",
    });
    await expect(drawer.getByTestId("drawer-status")).toHaveText("Changes Requested");
    await expect(drawer.getByTestId("drawer-workflow")).toContainText("Epic · Lead");
    await drawer.getByTestId("drawer-close").click();

    await card(page, "5").click();
    await expect(drawer.getByTestId("review-decision")).toBeVisible();
    await expect(drawer.getByTestId("drawer-commits")).toContainText("pr-1 @ h1");
    await drawer.getByTestId("comment-input").fill("LGTM");
    await drawer.getByTestId("review-approve").click();
    await expect.poll(() => api.count("ReviewDecision", "5")).toBe(1);
    expect(api.last("ReviewDecision", "5").body).toEqual({
      id: "5",
      action: "approve",
      comment: "LGTM",
      reviewed: { "pr-1": "h1" },
    });
  });

  test("shows the commits there are now when an approval is refused", async ({ page }) => {
    const api = mockApi([reviewing("h1")]);
    await page.clock.install();
    await api.install(page);
    await page.goto("/");
    await card(page, "5").click();
    const drawer = page.getByTestId("ticket-drawer");
    await expect(drawer.getByTestId("drawer-commits")).toContainText("pr-1 @ h1");
    // With no poll to bring them.
    await page.clock.pauseAt(Date.now() + 60_000);
    api.setTickets([reviewing("h2")]);
    api.refuse("ReviewDecision", { code: "failed_precondition", message: "pr-1 has moved", reason: "workflow_refused" });
    await drawer.getByTestId("review-approve").click();
    await expect(drawer).toContainText("pr-1 has moved");
    await expect(drawer.getByTestId("drawer-commits")).toContainText("pr-1 @ h2");
  });

  test("confirms cancelling an epic's open children by listing them", async ({ page }) => {
    const api = mockApi([
      ticket({
        id: "9",
        title: "Epic with children",
        status: "in_progress",
        workflow: { kind: "epic", role: "lead", stage: "lead_working", open_children: ["10", "11"] },
      }),
    ]);
    await api.install(page);
    await page.goto("/");
    await card(page, "9").click();
    await page.getByTestId("ticket-edit").click();
    const dialog = page.getByTestId("edit-ticket-dialog");
    const status = dialog.getByTestId("form-status");
    await status.selectOption("cancelled");
    const withChildren = dialog.getByTestId("form-with-children");
    await expect(withChildren).toBeVisible();
    await expect(dialog).toContainText("#10, #11");
    await withChildren.check();
    await dialog.getByTestId("form-submit").click();
    await expect.poll(() => api.count("UpdateTicket", "9")).toBe(1);
    expect(api.last("UpdateTicket", "9").body).toMatchObject({ status: "cancelled", with_children: true });
  });

  test.describe("cancelling a ticket that others wait on", () => {
    // The daemon refuses until it is told what they do.
    async function asked(page, waiting = [{ ticket: { id: "6", title: "Dependent" }, waits_on: "5" }]) {
      const api = mockApi([ticket({ id: "5", title: "Prerequisite", status: "open" }), ticket({ id: "6", title: "Dependent" })]);
      const allow = api.refuse("UpdateTicket", {
        code: "failed_precondition", message: "unfinished tickets wait on this one", reason: "needs_dependents_decision",
        dependents: { ticket: "5", dependents: waiting, choices: ["keep_blocked", "unblock", "replace"] },
      });
      await api.install(page);
      await page.goto("/");
      await card(page, "5").click();
      await page.getByTestId("ticket-edit").click();
      const dialog = page.getByTestId("edit-ticket-dialog");
      await expect(dialog.getByTestId("form-dependents")).toBeHidden();
      await dialog.getByTestId("form-status").selectOption("cancelled");
      await dialog.getByTestId("form-submit").click();
      await expect(dialog.getByTestId("form-dependents")).toBeVisible();
      expect(api.last("UpdateTicket", "5").body).toEqual({ id: "5", status: "cancelled" });
      return { api, allow, dialog, submit: dialog.getByTestId("form-submit") };
    }

    for (const choice of ["keep_blocked", "unblock"]) {
      test(`sends ${choice} for the tickets shown`, async ({ page }) => {
        const { api, allow, dialog, submit } = await asked(page);
        await expect(dialog.getByTestId("form-dependents")).toContainText("#6 Dependent");
        await submit.click();
        await expect(dialog.getByTestId("form-error")).toHaveText("Choose what the waiting tickets do");
        expect(api.count("UpdateTicket", "5")).toBe(1);
        allow();
        await dialog.getByTestId(`form-dependents-${choice}`).check();
        await submit.click();
        await expect(dialog).toBeHidden();
        expect(api.last("UpdateTicket", "5").body).toEqual({ id: "5", status: "cancelled", dependents: { choice, expect: ["6"] } });
      });
    }

    test("asks for the replacement, and names a child that is waited on", async ({ page }) => {
      const { api, allow, dialog, submit } = await asked(page, [{ ticket: { id: "6", title: "Dependent" }, waits_on: "8" }]);
      await expect(dialog.getByTestId("form-dependents")).toContainText("#6 Dependent (on #8)");
      await dialog.getByTestId("form-dependents-replace").check();
      await submit.click();
      await expect(dialog.getByTestId("form-error")).toHaveText("Give the ticket to wait on instead");
      allow();
      await dialog.getByTestId("form-replace-with").fill("#7");
      await submit.click();
      await expect(dialog).toBeHidden();
      expect(api.last("UpdateTicket", "5").body.dependents).toEqual({ choice: "replace", replace_with: "7", expect: ["6"] });
    });

    test("drops the question when the ticket isn't to be cancelled after all", async ({ page }) => {
      const { api, allow, dialog, submit } = await asked(page);
      allow();
      await dialog.getByTestId("form-status").selectOption("done");
      await expect(dialog.getByTestId("form-dependents")).toBeHidden();
      await submit.click();
      await expect(dialog).toBeHidden();
      expect(api.last("UpdateTicket", "5").body).toEqual({ id: "5", status: "done" });
    });
  });

  test("locks title and body when the ticket is linked to a GitHub issue", async ({ page }) => {
    const issueUrl = `https://github.com/${REPO}/issues/946`;
    const api = mockApi([
      ticket({
        id: "5",
        title: "Linked title",
        body: "Body owned by the issue",
        status: "in_progress",
        repos: [REPO],
        workflow: { kind: "task", role: "dev", stage: "dev_working" },
        github_issue: { repo: REPO, number: 946, url: issueUrl },
      }),
    ]);
    await api.install(page);
    await page.goto("/");

    await card(page, "5").click();
    const drawer = page.getByTestId("ticket-drawer");
    await expect(drawer).toBeVisible();
    const issueLink = drawer.getByTestId("drawer-issue-link");
    await expect(issueLink).toHaveText("GitHub issue #946");
    await expect(issueLink).toHaveAttribute("href", issueUrl);

    await drawer.getByTestId("ticket-edit").click();
    const dialog = page.getByTestId("edit-ticket-dialog");
    await expect(dialog).toBeVisible();
    await expect(dialog.getByTestId("form-title")).toBeDisabled();
    await expect(dialog.getByTestId("form-body")).toBeDisabled();
    await expect(dialog.getByTestId("form-title")).toHaveValue("Linked title");
    const hint = dialog.getByTestId("github-lock-hint");
    await expect(hint).toBeVisible();
    await expect(hint).toContainText("Locked by GitHub issue #946");
    await expect(hint.getByRole("link")).toHaveAttribute("href", issueUrl);

    // Other fields still save, and the PATCH never carries the locked fields.
    await dialog.getByTestId("form-repos").fill("lowaa/other");
    await dialog.getByTestId("form-status").selectOption("done");
    await dialog.getByTestId("form-submit").click();
    await expect(dialog).toBeHidden();
    expect(api.last("UpdateTicket", "5").body).toEqual({
      id: "5",
      repos: { repos: ["lowaa/other"] },
      status: "done",
    });
    await expect(drawer.getByTestId("drawer-title")).toHaveText("Linked title");
    await expect(drawer.getByTestId("drawer-body")).toHaveText("Body owned by the issue");
    await expect(drawer.getByTestId("drawer-status")).toHaveText("Done");
  });

  test("assigns and unassigns the ticket from the edit dialog", async ({ page }) => {
    const api = mockApi([ticket({ id: "1", title: "Unassigned task" })]);
    await api.install(page);
    await page.goto("/");

    await card(page, "1").click();
    const drawer = page.getByTestId("ticket-drawer");
    await drawer.getByTestId("ticket-edit").click();
    let dialog = page.getByTestId("edit-ticket-dialog");
    await dialog.getByTestId("form-assign").check();
    await dialog.getByTestId("form-submit").click();
    await expect(dialog).toBeHidden();
    expect(api.last("AssignTicket", "1").body).toEqual({ id: "1", assignee: "me" });
    expect(api.count("UpdateTicket", "1")).toBe(0);
    await expect(drawer.getByTestId("drawer-assignee")).toHaveText("maintainer");

    await drawer.getByTestId("ticket-edit").click();
    dialog = page.getByTestId("edit-ticket-dialog");
    await expect(dialog.getByTestId("form-assign")).toBeChecked();
    await dialog.getByTestId("form-assign").uncheck();
    await dialog.getByTestId("form-submit").click();
    await expect(dialog).toBeHidden();
    expect(api.last("AssignTicket", "1").body).toEqual({ id: "1" });
    await expect(drawer.getByTestId("drawer-assignee")).toHaveCount(0);
  });

  test("is half the desktop viewport wide and closes when clicking the board", async ({ page }) => {
    const api = mockApi([ticket({ id: "1", title: "Board task" })]);
    await api.install(page);
    await page.goto("/");

    await card(page, "1").click();
    const drawer = page.getByTestId("ticket-drawer");
    await expect(drawer).toBeVisible();
    const viewport = page.viewportSize();
    const box = await drawer.boundingBox();
    if (viewport.width > 720) {
      expect(Math.abs(box.width - viewport.width / 2)).toBeLessThanOrEqual(1);
    }

    await page.locator(".app-header").click({ position: { x: 10, y: 10 } });
    await expect(drawer).toBeHidden();
  });

  test("shows the daemon's refusal in the form and keeps it open", async ({ page }) => {
    const api = mockApi([
      ticket({
        id: "77",
        title: "Editable at first",
        body: "Body",
        status: "in_progress",
      }),
    ]);
    await api.install(page);
    api.refuse("UpdateTicket", { code: "failed_precondition", message: "title and body are locked by the linked GitHub issue #946" });
    await page.goto("/");

    await card(page, "77").click();
    await page.getByTestId("ticket-drawer").getByTestId("ticket-edit").click();
    const dialog = page.getByTestId("edit-ticket-dialog");
    await expect(dialog).toBeVisible();
    await dialog.getByTestId("form-title").fill("Hijacked title");
    await dialog.getByTestId("form-submit").click();

    const error = dialog.getByTestId("form-error");
    await expect(error).toBeVisible();
    await expect(error).toContainText("locked by the linked GitHub issue #946");
    await expect(dialog).toBeVisible();
    await expect(dialog.getByTestId("form-submit")).toBeEnabled();
    await dialog.getByTestId("form-cancel").click();
    await expect(dialog).toHaveCount(0);
    await expect(card(page, "77").getByTestId("ticket-title")).toHaveText("Editable at first");
  });
});
// jscpd:ignore-end

test("shows one coherent status on a blocked workflow ticket", async ({ page }) => {
  const api = mockApi([
    ticket({
      id: "8",
      title: "Blocked dev task",
      status: "in_progress",
      workflow: { kind: "task", role: "dev", stage: "dev_working" },
      blocked_by: [{ id: "4", title: "Blocker task", status: "in_progress" }],
    }),
    ticket({ id: "4", title: "Blocker task", status: "in_progress" }),
  ]);
  await api.install(page);
  await page.goto("/");
  await card(page, "8").click();
  const drawer = page.getByTestId("ticket-drawer");
  await expect(drawer.getByTestId("drawer-status")).toHaveText("Blocked");
  await expect(drawer.getByTestId("drawer-workflow")).toHaveText("Task · Dev");
  await expect(drawer.getByTestId("drawer-blocked-by")).toContainText("#4");
});
