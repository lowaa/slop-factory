import { test, expect } from "../../../dev-tools/browser/fixture.mjs";
import { mockApi, ticket, comment, REPO } from "./helpers.mjs";

const ISO = "2026-01-01T00:00:00.000Z";

// The tokens each mode must resolve to. Light is the original palette; dark
// must stay in step with it so neither mode silently drifts.
const LIGHT_TOKENS = {
  "--bg": "#f2f4f8",
  "--surface": "#fff",
  "--surface-alt": "#eef1f6",
  "--column-bg": "#e7ebf2",
  "--ink": "#1c2430",
  "--ink-muted": "#5b6675",
  "--line": "#d6dce6",
  "--line-strong": "#b8c2d3",
  "--accent": "#2563eb",
  "--accent-hover": "#1d4fd8",
  "--accent-ink": "#fff",
  "--danger": "#dc2626",
  "--danger-bg": "#fde8e8",
  "--danger-ink": "#991b1b",
  "--danger-border": "#f5c2c2",
  "--danger-solid": "#dc2626",
  "--danger-solid-hover": "#b91c1c",
  "--on-danger": "#fff",
  "--warn-ink": "#92400e",
  "--warn-bg": "#fef3c7",
  "--ok-ink": "#166534",
  "--ok-bg": "#dcfce7",
  "--info-ink": "#1e40af",
  "--info-bg": "#dbeafe",
  "--epic-ink": "#5b21b6",
  "--epic-bg": "#ede9fe",
  "--issue-ink": "#1f2937",
  "--issue-bg": "#e5e7eb",
  "--graph-grid": "rgb(37 99 235 / 4%)",
  "--graph-edge": "#7c8aa0",
  "--graph-edge-epic": "#8b5cf6",
  "--graph-epic-border": "#c4b5fd",
  "--graph-epic-bg": "#fbfaff",
  "--transcript-aside-border": "#7a8ea8",
  "--backdrop": "rgb(15 23 42 / 45%)",
};

const DARK_TOKENS = {
  "--bg": "#10141c",
  "--surface": "#181e29",
  "--surface-alt": "#212936",
  "--column-bg": "#141a23",
  "--ink": "#e7edf6",
  "--ink-muted": "#9eacbd",
  "--line": "#303a4a",
  "--line-strong": "#4a586d",
  "--accent": "#7fb1ff",
  "--accent-hover": "#9dc4ff",
  "--accent-ink": "#0b172c",
  "--danger": "#ff8d9c",
  "--danger-bg": "#3a1a22",
  "--danger-ink": "#ffc0c9",
  "--danger-border": "#7a3545",
  "--danger-solid": "#c0263d",
  "--danger-solid-hover": "#d43a51",
  "--on-danger": "#fff",
  "--warn-ink": "#fcd34d",
  "--warn-bg": "#3a2c12",
  "--ok-ink": "#86efac",
  "--ok-bg": "#123021",
  "--info-ink": "#93c5fd",
  "--info-bg": "#162a47",
  "--epic-ink": "#d8ccff",
  "--epic-bg": "#2c2350",
  "--issue-ink": "#d7deea",
  "--issue-bg": "#2a303b",
  "--graph-grid": "rgb(127 177 255 / 8%)",
  "--graph-edge": "#93a1b8",
  "--graph-edge-epic": "#b39cff",
  "--graph-epic-border": "#6a5aa8",
  "--graph-epic-bg": "#201d33",
  "--transcript-aside-border": "#8a9bb3",
  "--backdrop": "rgb(0 0 0 / 60%)",
};


function cssNumber(part) {
  return part.endsWith("%") ? Number(part.slice(0, -1)) / 100 : Number(part);
}

function linearChannel(value) {
  const v = value / 255;
  return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4;
}

function parseColor(value) {
  const text = value.trim();
  if (text.startsWith("#")) {
    const digits = text.slice(1);
    const full =
      digits.length === 3 || digits.length === 4
        ? [...digits].map((c) => c + c).join("")
        : digits;
    return {
      r: parseInt(full.slice(0, 2), 16),
      g: parseInt(full.slice(2, 4), 16),
      b: parseInt(full.slice(4, 6), 16),
      a: full.length === 8 ? parseInt(full.slice(6, 8), 16) / 255 : 1,
    };
  }
  const match = text.match(/rgba?\(([^)]+)\)/i);
  if (!match) throw new Error(`unexpected colour ${text}`);
  const parts = match[1].split(/[\s,/]+/).filter(Boolean);
  return {
    r: cssNumber(parts[0]),
    g: cssNumber(parts[1]),
    b: cssNumber(parts[2]),
    a: parts.length > 3 ? cssNumber(parts[3]) : 1,
  };
}

function expectColorMatches(actual, expected, label) {
  const a = parseColor(actual);
  const b = parseColor(expected);
  for (const channel of ["r", "g", "b"]) {
    expect(Math.abs(a[channel] - b[channel]), `${label} ${channel}: ${actual} vs ${expected}`).toBeLessThanOrEqual(1);
  }
  expect(Math.abs(a.a - b.a), `${label} alpha: ${actual} vs ${expected}`).toBeLessThanOrEqual(0.01);
}

const cssRgb = (hex) => {
  const { r, g, b } = parseColor(hex);
  return `rgb(${r}, ${g}, ${b})`;
};

function luminance({ r, g, b }) {
  return 0.2126 * linearChannel(r) + 0.7152 * linearChannel(g) + 0.0722 * linearChannel(b);
}

function contrastRatio(fg, bg) {
  const [hi, lo] = [luminance(fg), luminance(bg)].toSorted((a, b) => b - a);
  return (hi + 0.05) / (lo + 0.05);
}

// Reads the text colour and the effective opaque background of each matched
// element (compositing translucent ancestors), so the assertion checks what is
// actually painted rather than one token in isolation.
async function expectReadable(locator, label, minimum = 4.5, pseudo = null) {
  const samples = await locator.evaluateAll((els, pseudoElement) =>
    els.map((el) => {
      // Serialized into the page, so these helpers cannot be hoisted.
      // oxlint-disable-next-line unicorn/consistent-function-scoping -- serialized into page context
      const parse = (value) => {
        const match = value.match(/rgba?\(([^)]+)\)/i);
        if (!match) throw new Error(`unexpected colour ${value}`);
        const parts = match[1].split(/[\s,/]+/).filter(Boolean).map(Number);
        return { r: parts[0], g: parts[1], b: parts[2], a: parts.length > 3 ? parts[3] : 1 };
      };
      // oxlint-disable-next-line unicorn/consistent-function-scoping -- serialized into page context
      const blend = (top, bottom) => ({
        r: top.r * top.a + bottom.r * (1 - top.a),
        g: top.g * top.a + bottom.g * (1 - top.a),
        b: top.b * top.a + bottom.b * (1 - top.a),
        a: 1,
      });
      const layers = [];
      for (let node = el; node; node = node.parentElement) {
        const color = parse(getComputedStyle(node).backgroundColor);
        if (color.a > 0) layers.push(color);
        if (color.a >= 1) break;
      }
      let bg = { r: 255, g: 255, b: 255, a: 1 };
      for (let i = layers.length - 1; i >= 0; i--) bg = blend(layers[i], bg);
      const style = pseudoElement ? getComputedStyle(el, pseudoElement) : getComputedStyle(el);
      return {
        text: (el.textContent || "").trim().slice(0, 40),
        fg: parse(style.color),
        bg,
      };
    }),
    pseudo,
  );
  expect(samples.length, `${label}: expected at least one visible element`).toBeGreaterThan(0);
  for (const sample of samples) {
    const ratio = contrastRatio(sample.fg, sample.bg);
    expect(
      ratio,
      `${label} "${sample.text}" (${JSON.stringify(sample.fg)} on ${JSON.stringify(sample.bg)})`,
    ).toBeGreaterThanOrEqual(minimum);
  }
}

async function expectTokens(page, expected, mode) {
  const state = await page.evaluate((names) => {
    const styles = getComputedStyle(document.documentElement);
    return {
      colorScheme: styles.colorScheme,
      tokens: Object.fromEntries(names.map((name) => [name, styles.getPropertyValue(name).trim()])),
      bodyBg: getComputedStyle(document.body).backgroundColor,
      bodyInk: getComputedStyle(document.body).color,
    };
  }, Object.keys(expected));
  expect(state.colorScheme).toContain(mode);
  for (const [name, value] of Object.entries(expected)) {
    expectColorMatches(state.tokens[name], value, `${mode} token ${name}`);
  }
  expect(state.bodyBg).toBe(cssRgb(expected["--bg"]));
  expect(state.bodyInk).toBe(cssRgb(expected["--ink"]));
}

async function expectSurface(locator, token, expected) {
  const colors = await locator.evaluateAll((els) => els.map((el) => getComputedStyle(el).backgroundColor));
  expect(colors.length).toBeGreaterThan(0);
  for (const color of colors) {
    expect(color).toBe(cssRgb(expected[token]));
  }
}

function boardTickets() {
  return [
    ticket({
      id: "1",
      title: "Epic: dark theme",
      body: "Epic details",
      status: "open",
      background: true,
      workflow: { kind: "epic", role: "lead", stage: "lead_intake" },
    }),
    ticket({
      id: "2",
      title: "Dark tokens",
      body: "Body with **markdown**",
      status: "in_progress",
      assignee: "dev",
      parent: "1",
      repos: [REPO, "lowaa/go-server-kit"],
      urgent: true,
      urgent_reason: "Blocks release",
      auto_merge: true,
      blocked_by: [{ id: "3", title: "Review dark", status: "in_progress" }],
      github_issue: { repo: REPO, number: 946, url: `https://github.com/${REPO}/issues/946` },
      workflow: { kind: "task", role: "dev", stage: "dev_working", epic_id: "1", pr: "42" },
      comments: [comment("c1", { kind: "user" }, "A comment", ISO)],
    }),
    ticket({
      id: "3",
      title: "Review dark",
      status: "in_progress",
      workflow: { kind: "task", role: "review", stage: "reviewing" },
    }),
    ticket({
      id: "4",
      title: "Changes requested",
      status: "in_progress",
      workflow: { kind: "task", role: "dev", stage: "changes_requested" },
    }),
    ticket({
      id: "5",
      title: "Approved task",
      status: "in_progress",
      workflow: { kind: "task", role: "dev", stage: "approved" },
    }),
    ticket({
      id: "6",
      title: "Deployed task",
      status: "done",
      workflow: { kind: "deploy", role: "dev", stage: "done" },
    }),
    ticket({
      id: "7",
      title: "Cancelled task",
      status: "cancelled",
      workflow: { kind: "task", role: "dev", stage: "done" },
    }),
  ];
}

async function assertBoardReadable(page, expected) {
  const board = page.getByTestId("board");
  await expect(board).toBeVisible();
  await expect(page.getByTestId("ticket-card")).toHaveCount(7);
  await expectSurface(page.getByTestId("board").locator("section.column"), "--column-bg", expected);
  await expectSurface(page.getByTestId("ticket-card"), "--surface", expected);

  await expectReadable(board.locator(".column__title, .column__count"), "column heading");
  await expectReadable(
    board.locator(
      ".ticket-card__title, .ticket-card__id, .ticket-card__meta, .ticket-card__meta-item, .ticket-card__pr, .chip, .badge",
    ),
    "card text and labels",
  );

  // Every status/badge variant appears on the board, so a missing or low
  // contrast status colour fails here.
  for (const testId of ["blocked-badge", "urgent-badge", "epic-badge", "role-badge", "kind-badge", "issue-badge"]) {
    await expect(board.getByTestId(testId).first()).toBeVisible();
  }
  const badges = board.locator(".badge");
  const badgeVariants = await badges.evaluateAll((els) => [...new Set(els.map((el) => [...el.classList].find((name) => name.startsWith("badge--"))))]);
  expect(badgeVariants.toSorted()).toEqual([
    "badge--blocked",
    "badge--epic",
    "badge--issue",
    "badge--kind",
    "badge--muted",
    "badge--role",
    "badge--urgent",
  ]);
  await expect(badges.filter({ hasText: "Blocked" })).toHaveCSS("background-color", cssRgb(expected["--danger-solid"]));
  await expect(badges.filter({ hasText: "Blocked" })).toHaveCSS("color", cssRgb(expected["--on-danger"]));
  await expect(badges.filter({ hasText: "Urgent" })).toHaveCSS("background-color", cssRgb(expected["--warn-bg"]));
  await expect(page.locator(".ticket-card--urgent").first()).toHaveCSS("border-left-color", cssRgb(expected["--danger"]));

  // Graph view uses its own grid, edge and epic-node tokens.
  await page.getByTestId("view-graph").check();
  const graph = page.getByTestId("graph");
  await expect(graph).toBeVisible();
  await expectSurface(graph.getByTestId("graph-viewport"), "--surface", expected);
  const epicCard = graph.locator(".graph__node--epic .ticket-card").first();
  await expect(epicCard).toHaveCSS("background-color", cssRgb(expected["--graph-epic-bg"]));
  await expect(epicCard).toHaveCSS("border-top-color", cssRgb(expected["--graph-epic-border"]));
  await expectReadable(
    graph.locator(".graph__stage, .graph__hint, .ticket-card__title, .ticket-card__id, .ticket-card__meta, .badge, .chip"),
    "graph labels",
  );
  const edges = await graph.evaluate((el) => ({
    blocker: getComputedStyle(el.querySelector('[data-testid="graph-edge"][data-kind="blocker"]')).stroke,
    epic: getComputedStyle(el.querySelector('[data-testid="graph-edge"][data-kind="epic"]')).stroke,
  }));
  expectColorMatches(edges.blocker, expected["--graph-edge"], "graph blocker edge");
  expectColorMatches(edges.epic, expected["--graph-edge-epic"], "graph epic edge");
  await page.getByTestId("view-board").check();
  await expect(board).toBeVisible();
}

for (const scheme of ["light", "dark"]) {
  test.describe(`${scheme} colour scheme`, () => {
    test.use({ colorScheme: scheme });

    const expected = scheme === "dark" ? DARK_TOKENS : LIGHT_TOKENS;

    test("applies theme tokens and readable contrast across the board", async ({ page }) => {
      const api = mockApi(boardTickets());
      await api.install(page);
      await page.goto("/");
      await expectTokens(page, expected, scheme);
      await assertBoardReadable(page, expected);
    });

    test("themes the drawer, dialogs, popovers and banner with readable contrast", async ({ page }) => {
      const api = mockApi(boardTickets(), {
        inbox: [
          {
            id: 1,
            from: "t11-ac25e425bc3dad4a",
            to: "user",
            kind: "tell",
            body: "Unread message",
            status: "unread",
            answerable: true,
            created_at: ISO,
          },
        ],
        agents: [
          { id: "t1-working", ticket: "1", title: "Working", state: "working", since: ISO, harness: "pi", pool: "lead", note: "working note" },
          { id: "t1-waiting", ticket: "1", title: "Waiting", state: "waiting_merge", since: ISO, harness: "pi", pool: "lead" },
          { id: "t1-failed", ticket: "2", title: "Failed", state: "failed", since: ISO, harness: "pi", pool: "dev" },
          { id: "t1-queued", ticket: "3", title: "Queued", state: "queued", since: ISO, harness: "pi", pool: "dev" },
        ],
        transcripts: {
          "t1-working": [
            { pos: 1, at: ISO, kind: "user", text: "Please do the thing" },
            { pos: 2, at: ISO, kind: "assistant", text: "Implemented it" },
          ],
        },
        activity: [
          { seq: 1, at: ISO, type: "ticket.created", ticket: "1", payload: { kind: "created", by: { kind: "user" } } },
        ],
      });
      await api.install(page);
      await page.goto("/");
      await expectTokens(page, expected, scheme);

      // Drawer and edit dialog.
      await page.locator('[data-testid="ticket-card"][data-ticket-id="2"]').click();
      const drawer = page.getByTestId("ticket-drawer");
      await expect(drawer).toBeVisible();
      await expect(drawer.getByTestId("drawer-title")).toContainText("Dark tokens");
      await expectSurface(drawer, "--surface", expected);
      await expectReadable(
        drawer.locator(
          ".drawer__id, .drawer__title, .drawer__section-title, .drawer__text, .drawer__muted, .badge, .btn, .comment__author, .comment__time, .comment__body, .field__label",
        ),
        "drawer",
      );

      await drawer.getByTestId("ticket-edit").click();
      const dialog = page.getByTestId("edit-ticket-dialog");
      await expect(dialog).toBeVisible();
      await expectSurface(dialog, "--surface", expected);
      expect(await dialog.evaluate((el) => getComputedStyle(el, "::backdrop").backgroundColor)).not.toBe("rgba(0, 0, 0, 0)");
      await expectReadable(dialog.locator(".dialog__title, .field__label, .field__hint, .btn, .checkbox"), "edit dialog");
      await dialog.getByTestId("modal-close").click();
      await expect(dialog).toBeHidden();
      await drawer.getByTestId("drawer-close").click();
      await expect(drawer).toBeHidden();

      // Create dialog with the danger-coloured validation error.
      await page.getByTestId("new-ticket").click();
      const create = page.getByTestId("create-ticket-dialog");
      await expect(create).toBeVisible();
      await expectSurface(create, "--surface", expected);
      await expect(create.locator(".dialog__footer")).toHaveCount(1);
      const placeholderFields = create.locator("input[placeholder], textarea[placeholder]");
      await expect(placeholderFields.first()).toBeVisible();
      await expectReadable(placeholderFields, "create dialog placeholder", 4.5, "::placeholder");
      const placeholderColors = await placeholderFields.evaluateAll((els) =>
        els.map((el) => getComputedStyle(el, "::placeholder").color),
      );
      for (const color of placeholderColors) {
        expect(color).toBe(cssRgb(expected["--ink-muted"]));
      }
      await create.getByTestId("form-submit").click();
      await expect(create.getByTestId("form-error")).toBeVisible();
      await expectReadable(create.locator(".dialog__title, .field__label, .btn, .field__hint, .ticket-form__error"), "create dialog");
      await create.getByTestId("modal-close").click();
      await expect(create).toBeHidden();

      // Agents popover: info/warn/ok/danger status labels, plus a transcript.
      await page.getByTestId("agents-button").click();
      const agents = page.getByTestId("agents");
      await expect(agents).toBeVisible();
      await expectSurface(agents, "--surface", expected);
      const agentRow = (id) => agents.locator(`[data-testid="agent-row"][data-agent="${id}"]`);
      await expect(agentRow("t1-working")).toHaveCSS("background-color", cssRgb(expected["--surface-alt"]));
      await expect(agentRow("t1-working").getByTestId("agent-row-state")).toHaveCSS("background-color", cssRgb(expected["--ok-bg"]));
      await expect(agentRow("t1-waiting").getByTestId("agent-row-state")).toHaveCSS("background-color", cssRgb(expected["--warn-bg"]));
      await expect(agentRow("t1-failed").getByTestId("agent-row-state")).toHaveCSS("background-color", cssRgb(expected["--danger-bg"]));
      await expect(agentRow("t1-queued").getByTestId("agent-row-state")).toHaveCSS("background-color", cssRgb(expected["--info-bg"]));
      await expectReadable(
        agents.locator(".agents__id, .agents__state, .agents__note, .btn"),
        "agents popover",
      );
      await agentRow("t1-working").click();
      await expect(agents.getByTestId("transcript-entry")).toHaveCount(2);
      await expectReadable(agents.locator(".tx__kind, .tx__time, .tx__body"), "agent transcript");
      await expect(agents.locator(".tx--assistant").first()).toHaveCSS("border-left-color", cssRgb(scheme === "dark" ? "#8a9bb3" : "#7a8ea8"));
      await agents.getByTestId("agents-close").click();
      await expect(agents).toBeHidden();

      // Inbox popover, including the accent unread count.
      await page.getByTestId("inbox-button").click();
      const inbox = page.getByTestId("inbox");
      await expect(inbox).toBeVisible();
      await expectSurface(inbox, "--surface", expected);
      await expect(inbox.getByTestId("inbox-unread")).toHaveCSS("background-color", cssRgb(expected["--accent"]));
      await expect(inbox.getByTestId("inbox-unread")).toHaveCSS("color", cssRgb(expected["--accent-ink"]));
      await expectReadable(inbox.locator(".inbox__from, .inbox__kind, .inbox__preview, .inbox__meta, .inbox__time, .inbox__peer, .inbox__unread, .btn"), "inbox popover");
      await inbox.getByTestId("inbox-close").click();
      await expect(inbox).toBeHidden();

      // Activity popover.
      await page.getByTestId("activity-button").click();
      const activity = page.getByTestId("activity");
      await expect(activity).toBeVisible();
      await expect(activity.getByTestId("activity-row")).toHaveCount(1);
      await expectSurface(activity, "--surface", expected);
      await expectReadable(activity.locator(".activity__row, .activity__type, .activity__time, .activity__detail, .activity__ticket, .btn"), "activity popover");
      await activity.getByTestId("activity-close").click();
      await expect(activity).toBeHidden();

      // Refresh failure banner uses the danger surface colours.
      api.refuse("ListTickets", { code: "unavailable", message: "daemon unreachable" });
      await page.getByTestId("refresh").click();
      const banner = page.getByTestId("banner");
      await expect(banner).toBeVisible();
      await expect(banner).toHaveCSS("background-color", cssRgb(expected["--danger-bg"]));
      await expectReadable(banner.locator(".banner__text, .btn"), "error banner");
    });
  });
}

test("explicit data-theme overrides the system colour scheme", async ({ page }) => {
  const api = mockApi(boardTickets());
  await api.install(page);
  await page.emulateMedia({ colorScheme: "light" });
  await page.goto("/");
  await expectTokens(page, LIGHT_TOKENS, "light");

  await page.evaluate(() => document.documentElement.setAttribute("data-theme", "dark"));
  await expectTokens(page, DARK_TOKENS, "dark");

  await page.emulateMedia({ colorScheme: "dark" });
  await page.evaluate(() => document.documentElement.setAttribute("data-theme", "light"));
  await expectTokens(page, LIGHT_TOKENS, "light");
});
