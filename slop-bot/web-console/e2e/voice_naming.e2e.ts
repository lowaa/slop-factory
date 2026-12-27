import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";
import { eventually, scenario } from "./fixture.ts";
import { origin, voiceOrigin } from "./gateway.ts";
import { Desk, follow, type Step } from "./voice_desk.ts";

const heard = [
  "Hello, can you hear me?", "What moons does Jupiter have?", "Tell me about the moons of Jupiter.", "Switch to the Jupiter chat.",
  "Can you help me plan a birthday party?", "Switch to the Jupiter moons chat.", "Switch to the birthday party chat.", "Switch to the new chat.",
];
// What the model says of each that is named, before it fails.
const answers = ["Sourdough\nSourdough bread", "Jupiter\nJupiter moons", "Jupiter\nJupiter moons"];

const old = "Voice chat, 27 December at 12:05 pm";
const ids: Record<"review" | "old" | "jupiter" | "moons" | "party", string> = { review: "", old: "", jupiter: "", moons: "", party: "" };

const selected = (desk: Desk) => new URL(desk.page.url()).searchParams.get("chat")!;
const title = async (desk: Desk, id: string) => (await desk.call("GetChat", { id })).chat.title;
const called = ({ page }: Desk, name: string) => page.getByRole("link", { name: `${name}. Change conversation` }).waitFor();

// Lets go of turns that never end, as few can run at a time.
async function stops(desk: Desk, id: string) {
  await eventually(async () => {
    const { chat } = await desk.call("GetChat", { id });
    if (chat.live && chat.turnId) await desk.call("StopTurn", { id, turnId: chat.turnId });
    return Boolean(chat.live);
  }, false);
}

async function makes(desk: Desk) {
  const { page, tab } = desk;
  await page.getByRole("link", { name: /Change conversation$/ }).tap();
  await page.getByRole("button", { name: "New conversation" }).tap();
  await tab.announces("New conversation: New chat.");
  await called(desk, "New chat");
  return selected(desk);
}

async function namesOld(desk: Desk) {
  const { page, proxy, tab, voice } = desk;
  proxy.state.voice = await voice.start(heard, { answers });
  await page.goto(`${origin}/manage/?view=voice&chat=${ids.review}&panel=history`);
  const link = page.getByRole("link", { name: /^Sourdough/ });
  await link.waitFor();
  assert.match(await link.innerText(), /20\d\d/); // the time is still beside it
  assert.equal(await title(desk, ids.old), "Sourdough");
  await page.getByRole("link", { name: "Back to talking" }).tap();
  await tab.talk.waitFor();
}

async function afterAGreeting(desk: Desk) {
  const { tab } = desk;
  ids.jupiter = await makes(desk);
  await tab.utter();
  await tab.says("Hello, can you hear me?");
  await called(desk, "New chat");
  await tab.utter();
  await called(desk, "Jupiter");
  assert.equal(await title(desk, ids.jupiter), "Jupiter");
  await stops(desk, ids.jupiter);
}

async function aClash(desk: Desk) {
  const { tab } = desk;
  ids.moons = await makes(desk);
  await tab.utter();
  await called(desk, "Jupiter moons");
  await stops(desk, ids.moons);
  await tab.utter();
  await tab.announces("Now in Jupiter.");
  assert.equal(selected(desk), ids.jupiter);
}

async function withoutTheModel(desk: Desk) {
  const { page, tab } = desk;
  ids.party = await makes(desk);
  await tab.utter();
  await called(desk, "Birthday party");
  assert.equal(await page.getByRole("alert").count(), 0);
  await tab.utter();
  await tab.announces("Now in Jupiter moons.");
  assert.equal(selected(desk), ids.moons);
  await tab.utter();
  await tab.announces("Now in Birthday party.");
  assert.equal(selected(desk), ids.party);
}

async function theNewOne(desk: Desk) {
  const { page, tab } = desk;
  const made = await makes(desk);
  await page.getByRole("link", { name: /Change conversation$/ }).tap();
  await page.getByRole("link", { name: /^Review/ }).tap();
  await tab.announces("Now in Review.");
  await tab.utter();
  await tab.announces("Now in New chat.");
  assert.equal(selected(desk), made);
  assert.deepEqual(await desk.prompts(made), []);
}

async function byMoreOptions(desk: Desk) {
  const { page } = desk;
  const create = async (given: string) => {
    await page.goto(`${origin}/manage/?view=voice&panel=new`);
    await page.getByLabel("Title").fill(given);
    await page.getByRole("button", { name: "Create conversation" }).tap();
    await called(desk, given || "New chat");
    return (await desk.call("GetChat", { id: selected(desk) })).chat;
  };
  const { title: name, unnamed } = await create("");
  assert.deepEqual([name, unnamed], ["New chat", true]);
  assert.ok(!(await create("Holiday")).unnamed);
}

const steps: Step[] = [
  ["names one from before that had only its time", namesOld],
  ["names a new one after the first thing asked that isn't a greeting", afterAGreeting],
  ["gives a second one about the same a word more, and switches between them by voice", aClash],
  ["uses the first telling words when the model fails", withoutTheModel],
  ["finds the new one that has no name yet", theNewOne],
  ["leaves one made under More options to be named, unless it was given one", byMoreOptions],
];

await scenario("naming conversations on the Voice page of a phone", async (t, box) => {
  box.options.voice = { [origin]: voiceOrigin };
  const desk = await Desk.open(t, box);
  ids.old = await desk.create(old, "fixture/echo", true);
  await desk.call("SendPrompt", { id: ids.old, requestId: randomUUID(), text: "How do I get my sourdough to rise?", action: "PROMPT_ACTION_SEND" });
  await eventually(async () => Boolean((await desk.call("GetChat", { id: ids.old })).chat.live), false);
  // It never answers, so that no reply hurries a name.
  ids.review = await desk.create("Review", "fixture/hold");
  await follow(t, desk, steps);
});
