import assert from "node:assert/strict";
import { eventually, scenario } from "./fixture.ts";
import { origin, voiceOrigin } from "./gateway.ts";
import { Desk, follow, type Step } from "./voice_desk.ts";

const chats: Record<"review" | "long" | "planning" | "notes" | "ticket", string> = { review: "", long: "", planning: "", notes: "", ticket: "" };

const heard = [
  "Switch to the long work chat.", "Start on it.",
  "Switch to the release chat.", "Release notes.", "Say hello.",
  "Open the chat about ticket 1.", "Yes.", "Open the chat about ticket 99.",
  "Merge ticket 1.", "Perhaps later.", "What are we stuck on?", "Ticket 2.", "Send.",
  "Merge ticket 1.", "Discard.",
  "Go back to the last chat.",
  "Switch to the long wok cat.", "Yes.",
  "Call this chat Mars.", "Change the name back.", "Rename this chat to release notes.", "Switch to the Venus chat.",
];

const selected = (desk: Desk) => new URL(desk.page.url()).searchParams.get("chat");
const change = ({ page }: Desk) => page.getByRole("link", { name: /Change conversation$/ });

async function all(desk: Desk): Promise<{ id: string; title: string; scope: { kind: string; target?: string } }[]> {
  return (await desk.call("ListChats", { pageSize: 100 })).chats;
}

async function opened(desk: Desk) {
  const { page, proxy, tab, voice } = desk;
  proxy.state.voice = await voice.start(heard);
  await page.goto(`${origin}/manage/?view=voice&chat=${chats.review}`);
  await tab.status("The microphone is off.");
  await tab.talk.waitFor();
}

async function byName(desk: Desk) {
  const { page, tab } = desk;
  await tab.utter();
  await tab.announces("Now in Long work.");
  await tab.status("Now in Long work.");
  assert.equal(selected(desk), chats.long);
  await tab.utter();
  await page.getByRole("region", { name: "Conversation" }).getByText("Start on it.").waitFor();
  assert.deepEqual(await desk.prompts(chats.review), []);
  assert.deepEqual(await desk.prompts(chats.long), ["Start on it."]);
}

async function ambiguous(desk: Desk) {
  const { page, tab } = desk;
  const { chat: { turnId } } = await desk.call("GetChat", { id: chats.long });
  assert.ok(turnId);
  await tab.utter();
  await page.getByRole("heading", { name: "Which conversation?" }).waitFor();
  await tab.announces("Which one? First, Release notes. Second, Release planning.");
  assert.equal(selected(desk), chats.long);
  await tab.utter();
  await tab.announces("Now in Release notes.");
  assert.equal(selected(desk), chats.notes);
  await tab.utter();
  await eventually(async () => tab.spoken.join(), "echo:Say hello.");
  assert.deepEqual(await desk.prompts(chats.notes), ["Say hello."]);
  assert.deepEqual(await desk.prompts(chats.planning), []);
  // The one that was left is on the same turn.
  const left = await desk.call("GetChat", { id: chats.long });
  assert.deepEqual([left.chat.live, left.chat.turnId], [true, turnId]);
  assert.deepEqual(await desk.prompts(chats.long), ["Start on it."]);
}

async function forTicket(desk: Desk) {
  const { page, proxy, tab } = desk;
  await tab.utter();
  await tab.announces("There is no conversation for ticket 1 yet. Start one?");
  proxy.chat.loseReceipt = "CreateChat";
  await tab.utter();
  await page.getByRole("heading", { name: "Couldn’t confirm that was made" }).waitFor();
  await page.getByRole("button", { name: "Try again" }).tap();
  await tab.announces("New conversation: Ticket #1, Fix the login page.");
  chats.ticket = selected(desk)!;
  const made = (await all(desk)).filter(({ scope }) => scope.kind === "ticket");
  assert.deepEqual(made.map(({ id, scope }) => [id, scope.target]), [[chats.ticket, "1"]]);
  await tab.utter();
  await tab.announces("There is no ticket 99.");
  assert.equal(selected(desk), chats.ticket);
  assert.deepEqual(await desk.prompts(chats.ticket), []);
}

async function critical(desk: Desk) {
  const { page, tab } = desk;
  await tab.utter();
  await tab.announces("You said: Merge ticket 1. Ticket 1 is Fix the login page. Is that right?");
  await tab.utter();
  await tab.announces("I didn’t catch that. You said: Merge ticket 1. Say “send”, “discard” or the right number.");
  await tab.utter();
  await tab.announces("I’m waiting to hear whether to send a message. You said: Merge ticket 1. That can be hard to undo, so I check that 1 is right. Say “send”, “discard” or the right number.");
  await tab.utter();
  await tab.announces("You said: Merge ticket 2. Ticket 2 is Tidy the footer. Is that right?");
  assert.deepEqual(await desk.prompts(chats.ticket), []);
  await tab.utter();
  await eventually(async () => tab.spoken.at(-1), "echo:Merge ticket 2.");
  await tab.utter();
  await tab.announces("You said: Merge ticket 1.");
  await tab.utter();
  await page.getByText("Discarded. Nothing was sent.").waitFor();
  assert.equal(await page.getByRole("heading", { name: "Is this right?" }).count(), 0);
  assert.deepEqual(await desk.prompts(chats.ticket), ["Merge ticket 2."]);
}

async function goesBack(desk: Desk) {
  await desk.tab.utter();
  await desk.tab.announces("Now in Release notes.");
  assert.equal(selected(desk), chats.notes);
}

async function nearMiss(desk: Desk) {
  const { tab } = desk;
  const before = await desk.prompts(chats.notes);
  await tab.utter();
  await tab.announces("No conversation is called long wok cat. Did you mean Long work?");
  assert.equal(selected(desk), chats.notes);
  await tab.utter();
  await tab.announces("Now in Long work.");
  assert.equal(selected(desk), chats.long);
  assert.deepEqual(await desk.prompts(chats.notes), before);
  assert.deepEqual(await desk.prompts(chats.long), ["Start on it."]);
}

async function byTouch(desk: Desk) {
  const { page, tab } = desk;
  await change(desk).tap();
  await page.getByRole("heading", { name: "Conversations" }).waitFor();
  await page.getByRole("link", { name: /^Long work.*Working$/ }).waitFor();
  await page.getByRole("link", { name: /^Release planning/ }).tap();
  await tab.announces("Now in Release planning.");
  assert.equal(selected(desk), chats.planning);
  const before = (await all(desk)).length;
  await change(desk).tap();
  await page.getByRole("button", { name: "New conversation" }).tap();
  await tab.announces("New conversation: New chat.");
  const now = await all(desk);
  assert.equal(now.length, before + 1);
  const made = now.find(({ id }) => id === selected(desk))!;
  assert.equal(made.title, "New chat");
  // Like the one it was made from, so it answers.
  const { chat } = await desk.call("GetChat", { id: made.id });
  assert.equal(chat.settings.model, "fixture/echo");
}

const nameOf = async (desk: Desk, id: string) => (await desk.call("GetChat", { id })).chat.title;

async function renames(desk: Desk) {
  const { page, tab } = desk;
  const here = selected(desk)!;
  const before = await nameOf(desk, here);
  await tab.utter();
  await tab.announces("This chat is now called Mars.");
  assert.equal(await nameOf(desk, here), "Mars");
  await page.getByRole("link", { name: "Mars. Change conversation" }).waitFor();
  await tab.utter();
  await tab.announces(`This chat is now called ${before}.`);
  assert.equal(await nameOf(desk, here), before);
  await tab.utter();
  await tab.announces("This chat is now called Release notes. Another conversation is called that too.");
  await page.getByRole("button", { name: "Rename conversation" }).tap();
  await page.getByRole("textbox", { name: "Conversation title" }).fill("Venus");
  await page.getByRole("button", { name: "Save" }).tap();
  await tab.announces("This chat is now called Venus.");
  assert.equal(await nameOf(desk, here), "Venus");
  await change(desk).tap();
  await page.getByRole("link", { name: /^Release planning/ }).tap();
  await tab.announces("Now in Release planning.");
  await tab.utter();
  await tab.announces("Now in Venus.");
  assert.equal(selected(desk), here);
  assert.deepEqual(await desk.prompts(here), []);
}

async function leftAlone(desk: Desk) {
  const { chat } = await desk.call("GetChat", { id: chats.long });
  assert.equal(chat.live, true);
  assert.deepEqual(desk.proxy.state.answers.filter(line => line.includes("/StopTurn")), []);
  assert.deepEqual(desk.tab.spoken, ["echo:Say hello.", "echo:Merge ticket 2."]);
}

const steps: Step[] = [
  ["opens a conversation", opened],
  ["switches by name, and sends what follows to the new one alone", byName],
  ["asks which of two, and leaves the old one at work", ambiguous],
  ["makes one for a ticket once when the answer is lost, and none for a ticket that isn't there", forTicket],
  ["takes a correction, helps, and sends or discards a command that is hard to undo", critical],
  ["goes back to the last one", goesBack],
  ["asks about a misheard name said without “chat”, and goes there on a yes", nearMiss],
  ["switches and makes one by touch", byTouch],
  ["renames one by voice and by touch, and goes to it by its new name", renames],
  ["never stopped the work or read out what wasn't for here", leftAlone],
];

await scenario("changing conversations on the Voice page of a phone", async (t, box) => {
  box.options.voice = { [origin]: voiceOrigin };
  const desk = await Desk.open(t, box);
  for (const title of ["Fix the login page", "Tidy the footer"]) box.cli("ticket", "create", "--title", title, "--repo", "sample");
  chats.long = await desk.create("Long work", "fixture/hold");
  chats.planning = await desk.create("Release planning");
  chats.notes = await desk.create("Release notes");
  chats.review = await desk.create("Review");
  await follow(t, desk, steps);
});
