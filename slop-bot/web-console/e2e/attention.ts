import assert from "node:assert/strict";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import type { Page } from "playwright";
import type { fixture } from "./fixture.ts";

export const missingTool = "sample-tool";

const question = (tab: Page) => tab.locator("section").filter({ has: tab.getByText("Which colour?", { exact: true }) });

export function questions(db: DatabaseSync) {
  db.exec("PRAGMA busy_timeout=5000");
  const agent = db.prepare("SELECT id FROM agents WHERE ended_at IS NULL").get()?.id;
  assert.equal(typeof agent, "string");
  const add = db.prepare("INSERT INTO messages(sender,recipient,kind,body,created_at) VALUES(?, 'user','ask',?,?)");
  const ask = (text: string, permission: string | null = null) => {
    const id = add.run(String(agent), text, Date.now()).lastInsertRowid;
    db.prepare("INSERT INTO asks(message_id,recommendation,permission) VALUES(?, 'Blue', ?)").run(id, permission);
    return id;
  };
  return { ask, agent };
}

export async function decisions(page: Page, phone: Page, box: ReturnType<typeof fixture>, daemon: { origin: string; restart: () => Promise<void> }) {
  const db = new DatabaseSync(join(box.env.XDG_STATE_HOME, "slop-bot", "state.db"));
  try {
    const { ask, agent } = questions(db);
    const first = ask("Which colour?");
    ask("Which size?");
    const stale = ask("Tool", JSON.stringify({
      request_id: "withdrawn", tool: "Shell", input: { command: "echo sample" }, cwd: "/sample",
    }));
    const open = () => db.prepare("SELECT message_id FROM asks WHERE closed_at IS NULL").all().length;
    const notice = db.prepare("INSERT INTO messages(sender,recipient,kind,body,created_at) VALUES(?, 'user','system',?,?)");
    for (let i = 0; i < 2; i++) notice.run(String(agent), "Sample notice told twice", Date.now());
    await Promise.all([page, phone].map(tab => tab.goto(daemon.origin + "/?view=attention")));
    await sameAttention(page, box);
    await putOff(page, box);
    await question(phone).getByLabel("Send answer").fill("Blue");
    await question(phone).getByRole("link").tap();
    assert.equal(new URL(phone.url()).searchParams.get("item"), "ask-" + first);
    await phone.getByRole("button", { name: "Back to work" }).tap();
    assert.equal(await question(phone).getByLabel("Send answer").inputValue(), "Blue");
    assert.ok(await phone.locator("main .scroll").evaluate(el => el.scrollWidth <= el.clientWidth));

    await page.getByLabel("Send message").fill("merge");
    let committed = false;
    const sent: string[] = [];
    await page.route("**/SendMessage", async route => {
      sent.push(route.request().postDataJSON().requestId);
      const result = await route.fetch();
      committed = result.ok();
      // Lose only the first response; the retry is allowed to reach the daemon.
      if (sent.length === 1) await route.abort();
      else await route.fulfill({ response: result });
    });
    await page.getByRole("button", { name: "Send message" }).dblclick();
    await page.getByText("Outcome unknown. Retry the same request to check.").waitFor();
    assert.ok(committed);
    assert.equal(sent.length, 1, "a double click sends one request");
    assert.match(sent[0], /^[0-9a-f]{32}$/, "attention actions use the shared request ID format");
    await page.getByRole("button", { name: "Retry same request" }).click();
    await page.getByText("Message queued for " + agent, { exact: true }).waitFor();
    assert.deepEqual(sent, [sent[0], sent[0]], "a retry resends the same request ID");
    await page.unroute("**/SendMessage");
    assert.equal(open(), 3);
    assert.equal(db.prepare("SELECT count(*) AS n FROM messages WHERE body='merge'").get()?.n, 1);
    assert.equal(db.prepare("SELECT * FROM merge_grants").get(), undefined);

    await compete(page, phone, db);
    await stalePermission(page, db, stale);
    assert.equal(open(), 1);
    await retryAfterRestart(phone, daemon.restart, String(agent));
    assert.equal(db.prepare("SELECT count(*) AS n FROM messages WHERE body='Review the sample'").get()?.n, 1);
  } finally {
    db.close();
  }
}

// The page shows what `slop-bot status` says needs attention, item for item.
async function sameAttention(page: Page, box: ReturnType<typeof fixture>) {
  await page.getByRole("heading", { name: "Message from " }).filter({ hasText: "2 times" }).waitFor();
  const cli = JSON.parse(box.cli("status", "-o", "json")).attention;
  const web = await page.evaluate(async () => {
    const response = await fetch("/api/slopbot.web.v1.WebService/GetDashboard", {
      method: "POST", headers: { "Connect-Protocol-Version": "1", "Content-Type": "application/json" }, body: "{}",
    });
    return (await response.json()).attention;
  });
  type Item = { kind: string; check?: string; text?: string; count: number | string; agent?: string; ticket?: string; ask?: number | string; messages?: number[]; messageIds?: string[] };
  const key = (i: Item) => [i.kind, String(i.count), i.agent ?? "", i.ticket ?? "", String(i.ask ?? 0), i.check ?? "", (i.messages ?? i.messageIds ?? []).join(",")].join("/");
  const twice = cli.unread.filter((i: Item) => i.text === "Sample notice told twice");
  assert.deepEqual(twice.map((i: Item) => i.count), [2], "the notice told twice is one item");
  assert.deepEqual(web.items.map(key), cli.items.map(key));
  assert.equal(Number(web.count), cli.count);
  assert.deepEqual(web.unread.map(key), cli.unread.map(key));
  assert.equal(Number(web.unreadCount), cli.unread_count);
  // The daemon ran doctor itself, and the fixture requires a tool that isn't there.
  assert.deepEqual(cli.items.filter((i: Item) => i.kind === "doctor").map((i: Item) => i.check), ["prerequisites, " + missingTool]);
  await page.getByRole("heading", { name: "Failing check" }).waitFor();
  await page.getByText("prerequisites, " + missingTool, { exact: true }).waitFor();
  await page.getByRole("heading", { name: "Needs attention · " + cli.count }).waitFor();
  await page.getByRole("heading", { name: "Unread messages · " + cli.unread_count }).waitFor();
}

// "Not now" takes an agent-filed ticket off the count, and is undone from
// its own list.
async function putOff(page: Page, box: ReturnType<typeof fixture>) {
  const attention = () => JSON.parse(box.cli("status", "-o", "json")).attention;
  const before = attention().count;
  const id = JSON.parse(box.cli("ticket", "create", "--title", "Tidy samples", "--repo", "sample", "-o", "json")).id;
  const tickets = new DatabaseSync(join(box.env.XDG_DATA_HOME, "slop-bot", "tickets.db"));
  try {
    tickets.exec("PRAGMA busy_timeout=5000");
    tickets.prepare("UPDATE tickets SET created_by_agent='worker', parent_id=1 WHERE id=?").run(id);
  } finally {
    tickets.close();
  }
  await page.reload();
  const filed = page.locator("section").filter({ hasText: "Tidy samples" });
  await page.getByRole("heading", { name: "Needs attention · " + (before + 1) }).waitFor();
  await filed.getByLabel(/^Reason to put it off/).fill("After the release");
  await filed.getByRole("button", { name: "Not now" }).click();
  await page.getByText("Put off #" + id, { exact: true }).waitFor();
  await page.getByRole("heading", { name: "Put off · 1" }).waitFor();
  await page.getByRole("heading", { name: "Needs attention · " + before }).waitFor();
  await filed.getByText("After the release", { exact: true }).waitFor();
  assert.equal(attention().count, before);
  assert.deepEqual(attention().put_off.map((i: { ticket: string; reason: string }) => [i.ticket, i.reason]), [[id, "After the release"]]);
  await page.getByRole("button", { name: "Bring back #" + id }).click();
  await page.getByRole("heading", { name: "Needs attention · " + (before + 1) }).waitFor();
  box.cli("ticket", "cancel", id);
  await filed.waitFor({ state: "detached" });
}

async function compete(page: Page, phone: Page, db: DatabaseSync) {
  // Hold a real submission until the other tab has committed its answer.
  const held = page.waitForRequest(r => r.url().endsWith("/AnswerQuestion"));
  let release!: () => void;
  const waiting = new Promise<void>(resolve => { release = resolve; });
  await page.route("**/AnswerQuestion", async route => {
    await waiting;
    await route.continue();
  }, { times: 1 });
  await question(page).getByLabel("Send answer").fill("Red");
  await question(page).getByRole("button", { name: "Send answer" }).press("Enter");
  const refused = await held;
  assert.match(refused.postDataJSON().requestId, /^[0-9a-f]{32}$/, "attention actions use the shared request ID format");
  await question(phone).getByRole("button", { name: "Send answer" }).tap();
  await phone.getByText(/Answer queued for/).waitFor();
  release();
  // The daemon's refusal text is shown as-is, as every form shows it, and a
  // refusal never locks the page into retrying it.
  await page.getByText("target or request changed, refresh").waitFor();
  assert.equal(await page.getByRole("button", { name: "Retry same request" }).count(), 0);
  await question(page).waitFor({ state: "detached" });
  await page.getByText("Which size?", { exact: true }).waitFor();
  // The refused submission's refresh is still settling while the next question
  // renders; once it lands the refusal leaves that action free to submit.
  await page.waitForFunction(() => {
    const answer = [...document.querySelectorAll("section")]
      .find(section => section.textContent?.includes("Which size?"))
      ?.querySelector<HTMLTextAreaElement>("textarea");
    return !!answer && !answer.disabled;
  });
  assert.equal(db.prepare("SELECT count(*) AS n FROM messages WHERE kind='answer'").get()?.n, 1);
  assert.match(String(db.prepare("SELECT body FROM messages WHERE kind='answer'").get()?.body), /Blue$/);
}

async function stalePermission(page: Page, db: DatabaseSync, stale: number | bigint) {
  await page.getByText(/echo sample/).waitFor();
  await page.route("**/DecidePermission", async route => {
    db.prepare("UPDATE asks SET closed_at=2 WHERE message_id=?").run(stale);
    await route.continue();
  }, { times: 1 });
  const rejected = page.waitForRequest(r => r.url().endsWith("/DecidePermission"));
  await page.getByRole("button", { name: "Allow once" }).click();
  const request = await rejected;
  assert.match(request.postDataJSON().requestId, /^[0-9a-f]{32}$/, "attention actions use the shared request ID format");
  assert.equal((await request.response())?.status(), 400);
  await page.getByText(/echo sample/).waitFor({ state: "detached" });
}

async function retryAfterRestart(phone: Page, restart: () => Promise<void>, agent: string) {
  await phone.getByLabel("Send message").fill("Review the sample");
  await phone.route("**/SendMessage", async route => {
    assert.ok((await route.fetch()).ok());
    await route.abort();
  }, { times: 1 });
  await phone.getByRole("button", { name: "Send message" }).tap();
  await phone.getByText(/Outcome unknown/).waitFor();
  await restart();
  await phone.getByRole("button", { name: "Retry same request" }).tap();
  await phone.getByText("Message queued for " + agent, { exact: true }).waitFor();
}
