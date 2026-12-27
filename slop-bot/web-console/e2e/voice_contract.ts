import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";
import type { TestContext } from "node:test";
import type { Page } from "playwright";
import type { ChatQuery, ChatState, NewChat, Prompt } from "../src/voice/voice_chat.ts";
import { eventually } from "./fixture.ts";

interface StoredMessage { id: string; role: string; body: string; requestId?: string }

// What a case needs besides the interface under test. An adapter's test
// supplies it, so that a proxy can cut its own connection in its own way.
export interface World {
  page: Page;
  // The chat as the daemon has it, without going through the adapter.
  stored(chat: string): Promise<{ live: boolean; turn?: string; messages: StoredMessage[] }>;
  create(title: string, model: string): Promise<string>;
  setModel(chat: string, model: string): Promise<void>;
  // Loses the response to the next such call after the daemon accepted it.
  loseReceipt(call: "SendPrompt" | "CreateChat"): void;
  // Cuts the stream that next carries this text, until restore.
  sever(text: string): Promise<void>;
  restore(): void;
  expire(message: string): void;
  restartDaemon(): Promise<void>;
}

const prompt = (chat: string, text: string, requestId: string = randomUUID()): Prompt => ({ chat, text, requestId, action: "start" });
const create = (page: Page, chat: NewChat) => page.evaluate(c => window.voice.create(c), chat);
const list = (page: Page, query: ChatQuery) => page.evaluate(async q => (await window.voice.chat.list(q)).chats.map(({ id }) => id), query);
const send = (page: Page, value: Prompt) => page.evaluate(p => window.voice.send(p), value);
const follow = (page: Page, chat: string) => page.evaluate(id => window.voice.follow(id), chat);
const leave = (page: Page, chat: string) => page.evaluate(id => window.voice.leave(id), chat);
const saved = (page: Page, chat: string) => page.evaluate(id => window.voice.saved(id), chat);
const cancel = (page: Page, chat: string, turn: string) => page.evaluate(ids => window.voice.chat.cancel(ids[0], ids[1]), [chat, turn]);
const status = (page: Page, chat: string, expected: string) =>
  eventually(() => page.evaluate(id => window.voice.status(id), chat), expected);
const state = <K extends keyof ChatState>(page: Page, chat: string, key: K, expected: ChatState[K]) =>
  eventually(async () => (await page.evaluate(id => window.voice.state(id), chat))?.[key], expected);

async function idle(world: World, chat: string) {
  await eventually(async () => (await world.stored(chat)).live, false);
}

// Everything after what the page began with, once and in order, with each
// reply spoken once. Returns the stored messages.
async function complete(world: World, chat: string) {
  const { messages } = await world.stored(chat);
  await eventually(async () => (await saved(world.page, chat)).cursor, messages.at(-1)!.id);
  const { given, spoken } = await saved(world.page, chat);
  assert.deepEqual(given, messages.map(m => m.id));
  assert.deepEqual(spoken, messages.filter(m => m.role === "assistant").map(m => m.id));
  return messages;
}

async function selection(world: World) {
  const { page } = world;
  const one = await world.create("Contract one", "fixture/echo");
  const two = await world.create("Contract two", "fixture/echo");
  const found = await page.evaluate(() => window.voice.chat.list({ search: "Contract" }));
  assert.deepEqual(found.chats.map(c => [c.id, c.title]), [[two, "Contract two"], [one, "Contract one"]]);
  await follow(page, one);
  await follow(page, two);
  await status(page, two, "live");
  await send(page, prompt(one, "for one"));
  await send(page, prompt(two, "for two"));
  await idle(world, one);
  await idle(world, two);
  const texts = async (chat: string) => (await complete(world, chat)).map(m => m.body).join();
  assert.match(await texts(one), /^for one,echo:for one/);
  assert.match(await texts(two), /^for two,echo:for two/);
  // Leaving one chat for the other changes nothing in it.
  await leave(page, one);
  await send(page, prompt(one, "after leaving"));
  await idle(world, one);
  assert.equal((await world.stored(one)).messages.length, 4);
  assert.equal((await saved(page, one)).given.length, 2);
}

async function latestFirst(world: World) {
  const { page } = world;
  const search = "Latest";
  const old = await world.create("Latest one", "fixture/echo");
  const recent = await world.create("Latest two", "fixture/echo");
  await send(page, prompt(old, "back to this one"));
  await idle(world, old);
  assert.deepEqual(await list(page, { search, recent: true }), [old, recent]);
  assert.deepEqual(await list(page, { search }), [recent, old]);
  const first = await page.evaluate(q => window.voice.chat.list(q), { search, recent: true, size: 1 });
  assert.deepEqual(first.chats.map(({ id }) => id), [old]);
  assert.deepEqual(await list(page, { search, recent: true, size: 1, page: first.next }), [recent]);
}

async function creation(world: World) {
  const { page } = world;
  const title = "Created once";
  const settings = { harness: "pi", model: "fixture/hold", effort: "", mode: "management" };
  const scope = { kind: "repository", target: "sample" };
  const wanted = { requestId: randomUUID(), title, scope, settings };
  world.loseReceipt("CreateChat");
  assert.equal(await create(page, wanted), "unknown: unreachable");
  const made = await create(page, wanted);
  assert.ok(typeof made === "object");
  assert.deepEqual([made.title, made.scope, made.settings, made.working], [title, scope, settings, false]);
  assert.equal(await create(page, { ...wanted, title: "Another" }), "refused: conflict");
  assert.deepEqual(await list(page, { scope, search: title }), [made.id]);
  assert.deepEqual(await list(page, { scope: { kind: "global", target: "" }, search: title }), []);
  assert.equal(made.unnamed, false);
  const nowhere = { requestId: randomUUID(), title: "Nowhere", scope: { kind: "ticket", target: "999" } };
  assert.equal(await create(page, nowhere), "refused: missing");
  assert.deepEqual(await list(page, { search: "Nowhere" }), []);
  await follow(page, made.id);
  await send(page, prompt(made.id, "to the new one"));
  assert.deepEqual((await world.stored(made.id)).messages.map(m => m.body), ["to the new one"]);
  assert.equal(await cancel(page, made.id, (await world.stored(made.id)).turn!), "cancelled");
  await idle(world, made.id);
  // A browser has six connections to a host, and each chat followed takes one.
  await leave(page, made.id);
}

async function naming(world: World) {
  const { page } = world;
  const made = await create(page, { requestId: randomUUID(), title: "New chat", unnamed: true, scope: { kind: "global", target: "" }, settings: { harness: "pi", model: "fixture/echo", effort: "", mode: "" } });
  assert.ok(typeof made === "object");
  assert.equal(made.unnamed, true);
  assert.ok(Date.parse(made.created) > 0);
  const { id } = made;
  const beginning = () => page.evaluate(chat => window.voice.chat.beginning(chat), id);
  assert.deepEqual(await beginning(), []);
  await send(page, prompt(id, "the first thing"));
  await idle(world, id);
  assert.deepEqual((await beginning()).map(m => [m.role, m.text]), [["user", "the first thing"], ["assistant", "echo:the first thing:"]]);
  const name = (title: string) => page.evaluate(([chat, to]) => window.voice.name(chat, to), [id, title] as const);
  const named = await name("Named");
  assert.ok(typeof named === "object");
  assert.deepEqual([named.title, named.unnamed], ["Named", false]);
  assert.equal(await name("Again"), "refused: changed");
}

async function idempotentSends(world: World) {
  const { page } = world;
  const chat = await world.create("Sends", "fixture/hold");
  await follow(page, chat);
  const first = prompt(chat, "only once");
  world.loseReceipt("SendPrompt");
  assert.equal(await send(page, first), "unknown: unreachable");
  const accepted = (await world.stored(chat)).messages;
  assert.deepEqual(accepted.map(m => m.requestId), [first.requestId]);
  assert.deepEqual(await Promise.all([send(page, first), send(page, first)]), [accepted[0].id, accepted[0].id]);
  assert.equal(await send(page, { ...first, text: "changed" }), "refused: conflict");
  assert.equal(await send(page, prompt(chat, "a second turn")), "refused: changed");
  const { messages, turn } = await world.stored(chat);
  assert.equal(messages.length, 1);
  assert.equal(turn, accepted[0].id);
  await state(page, chat, "turn", turn);
  assert.equal(await cancel(page, chat, turn), "cancelled");
  await idle(world, chat);
}

async function droppedMidTurn(world: World) {
  const { page } = world;
  const chat = await world.create("Dropped", "fixture/scroll");
  await follow(page, chat);
  await status(page, chat, "live");
  const severed = world.sever("step-00");
  await send(page, prompt(chat, "keep going"));
  await severed;
  await status(page, chat, "reconnecting");
  await idle(world, chat);
  const before = await saved(page, chat);
  world.restore();
  // One prompt, 70 steps and the reply: more than one batch was missed.
  const messages = await complete(world, chat);
  assert.equal(messages.length, 72);
  assert.match(messages[71].body, /^echo:keep going/);
  assert.ok(before.given.length <= 40);
  const kinds = await page.evaluate(id => window.voice.log(id).map(e => e.kind === "status" ? e.status : e.messages.length), chat);
  const reconnected = kinds.slice(kinds.lastIndexOf("reconnecting") + 1);
  const missed = reconnected.slice(0, reconnected.indexOf("live")).reduce((sum: number, n) => sum + Number(n), 0);
  assert.equal(missed, 72 - before.given.length);
}

async function offlineMidTurn(world: World) {
  const { page } = world;
  const chat = await world.create("Offline", "fixture/hold");
  await follow(page, chat);
  const turn = await send(page, prompt(chat, "long work"));
  await state(page, chat, "turn", turn);
  await page.context().setOffline(true);
  await status(page, chat, "offline");
  assert.equal(await send(page, { ...prompt(chat, "unsent"), action: "queue", turn }), "unknown: unreachable");
  await page.context().setOffline(false);
  await status(page, chat, "live");
  const { live, turn: running } = await world.stored(chat);
  assert.deepEqual({ live, running }, { live: true, running: turn });
  assert.equal((await complete(world, chat)).length, 1);
  // The page comes back from its saved cursor to the same running turn.
  await page.reload();
  await follow(page, chat);
  await state(page, chat, "turn", turn);
  await send(page, { ...prompt(chat, "and then"), action: "queue", turn });
  await complete(world, chat);
  assert.equal(await cancel(page, chat, turn), "cancelled");
  await idle(world, chat);
}

async function reloadedMidTurn(world: World) {
  const { page } = world;
  const chat = await world.create("Reloaded", "fixture/scroll");
  await follow(page, chat);
  await status(page, chat, "live");
  const severed = world.sever("step-00");
  await send(page, prompt(chat, "while away"));
  await severed;
  await page.reload();
  world.restore();
  await idle(world, chat);
  await follow(page, chat);
  assert.equal((await complete(world, chat)).length, 72);
  // Nothing already given or spoken comes back a second time.
  await page.reload();
  await follow(page, chat);
  await status(page, chat, "live");
  await complete(world, chat);
}

async function expiredCursor(world: World) {
  const { page } = world;
  const chat = await world.create("Expired", "fixture/echo");
  await follow(page, chat);
  await send(page, prompt(chat, "first"));
  await idle(world, chat);
  const { length } = await complete(world, chat);
  const { cursor, spoken } = await saved(page, chat);
  await leave(page, chat);
  world.expire(cursor!);
  await follow(page, chat);
  await status(page, chat, "live");
  const history = await page.evaluate(id => window.voice.log(id).filter(e => e.kind === "history").map(e => e.messages.length), chat);
  assert.deepEqual(history, [length - 1]);
  assert.deepEqual((await saved(page, chat)).spoken, spoken);
  await send(page, prompt(chat, "second"));
  await idle(world, chat);
  await eventually(async () => (await saved(page, chat)).spoken.length, 2);
}

async function restarted(world: World) {
  const { page } = world;
  const chat = await world.create("Restarted", "fixture/hold");
  await follow(page, chat);
  const work = prompt(chat, "interrupted");
  await send(page, work);
  await world.restartDaemon();
  await status(page, chat, "live");
  await state(page, chat, "working", false);
  const messages = await complete(world, chat);
  assert.match(messages.at(-1)!.body, /Turn cancelled|Interrupted by daemon restart/);
  // The receipt outlives the daemon, so an old retry starts nothing.
  assert.equal(await send(page, work), messages[0].id);
  assert.equal((await world.stored(chat)).live, false);
}

async function cancellation(world: World) {
  const { page } = world;
  const chat = await world.create("Cancelled", "fixture/echo");
  await follow(page, chat);
  const ended = await send(page, prompt(chat, "short"));
  await idle(world, chat);
  await world.setModel(chat, "fixture/hold");
  const turn = await send(page, prompt(chat, "long"));
  await state(page, chat, "turn", turn);
  assert.equal(await cancel(page, chat, ended), "not_running");
  await leave(page, chat);
  assert.equal((await world.stored(chat)).turn, turn);
  await follow(page, chat);
  assert.equal(await cancel(page, chat, turn), "cancelled");
  await state(page, chat, "working", false);
  assert.match((await world.stored(chat)).messages.at(-1)!.body, /Turn cancelled/);
  assert.equal(await cancel(page, chat, turn), "not_running");
}

async function joining(world: World) {
  const { page } = world;
  const chat = await world.create("Joined", "fixture/hold");
  await follow(page, chat);
  const turn = await send(page, prompt(chat, "fix it"));
  await state(page, chat, "turn", turn);
  const join = (text: string): Prompt => ({ chat, text, requestId: randomUUID(), action: "join", turn });
  // This harness takes nothing into a running turn, so it has to wait.
  const more = await send(page, join("but change nothing yet"));
  await eventually(async () => (await page.evaluate(id => window.voice.state(id), chat))?.queued.join(), more);
  assert.equal((await world.stored(chat)).turn, turn);
  assert.equal(await cancel(page, chat, turn), "cancelled");
  await idle(world, chat);
  assert.equal(await send(page, join("too late")), "refused: changed");
  assert.deepEqual((await world.stored(chat)).messages.filter(m => m.body === "too late"), []);
  await leave(page, chat);
}

const cases = {
  "selects chats without their messages crossing": selection,
  "lists the chats last used first": latestFirst,
  "creates a chat once when its answer is lost": creation,
  "names a chat after how it began, unless it has a name": naming,
  "accepts a prompt once when its receipt is lost": idempotentSends,
  "joins a prompt to a running turn, and to no other": joining,
  "recovers a stream dropped mid-turn": droppedMidTurn,
  "leaves a turn running through an offline spell and a reload": offlineMidTurn,
  "resumes from its saved cursor after a reload mid-turn": reloadedMidTurn,
  "replaces an expired cursor without speaking": expiredCursor,
  "recovers from a daemon restart": restarted,
  "cancels only the turn it names": cancellation,
};

// Every VoiceChat adapter passes this. The page has it as window.voice.
export async function voiceContract(t: TestContext, world: World) {
  for (const [name, run] of Object.entries(cases)) {
    await t.test(name, () => run(world)); // oxlint-disable-line no-await-in-loop -- the cases share one page
  }
}
