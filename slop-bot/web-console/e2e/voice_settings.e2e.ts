import assert from "node:assert/strict";
import { eventually, scenario } from "./fixture.ts";
import { origin, voiceOrigin } from "./gateway.ts";
import { CloudVoice } from "./slop_voice.ts";
import { Desk, follow, type Step } from "./voice_desk.ts";

const heard = ["Summarise the review.", "And the tests?", "Give me more detail.", "In the other one.", "After the reload.", "Without the cloud."];

const cloud = new CloudVoice();
let other = "";
// Everything that Slop Voice sent the browser.
const received: Promise<string>[] = [];

const open = ({ page }: Desk, chat: string, panel = "") => page.goto(`${origin}/manage/?view=voice&chat=${chat}${panel && "&panel=" + panel}`);
// The fixture ends its echo with a colon, and what it was given.
const inputs = () => cloud.asked.map(({ input }) => /echo:[^:]*/.exec(input)![0]);

async function chosen(desk: Desk) {
  const { page, tab, chat } = desk;
  await open(desk, chat);
  await tab.status("The microphone is off.");
  await page.getByRole("link", { name: "Voice settings" }).tap();
  await page.getByRole("combobox", { name: "Speaks" }).selectOption("cloud");
  await page.getByRole("combobox", { name: "Voice", exact: true }).selectOption("verse");
  await page.getByRole("link", { name: "Back to talking" }).tap();
  await page.getByRole("region", { name: "Let your words leave this machine?" }).getByText(/The words to be spoken go through 127.0.0.1/).waitFor();
}

async function refused(desk: Desk) {
  const { page, tab } = desk;
  await tab.utter();
  await tab.says("echo:Summarise the review.");
  await page.getByText(/wasn’t read aloud, as you haven’t allowed/).waitFor();
  assert.deepEqual(inputs(), []);
}

async function allowed(desk: Desk) {
  const { page, tab } = desk;
  await page.getByRole("button", { name: "Allow", exact: true }).tap();
  await page.getByRole("link", { name: /^Uses 127\.0\.0\.1/ }).waitFor();
  await tab.utter();
  await eventually(async () => inputs().join(), "echo:And the tests?");
  assert.deepEqual(cloud.asked.map(({ voice, authorization }) => [voice, authorization]), [["verse", "Bearer " + cloud.key]]);
  assert.deepEqual(await desk.prompts(), ["Summarise the review.", "And the tests?"]);
}

async function moreDetail(desk: Desk) {
  await desk.tab.utter();
  await eventually(async () => inputs().length, 2);
  assert.equal(inputs()[1], "echo:And the tests?");
  assert.equal((await desk.prompts()).length, 2);
}

async function elsewhere(desk: Desk) {
  const { page, tab } = desk;
  await open(desk, other);
  await tab.status("The microphone is off.");
  assert.equal(await page.getByRole("link", { name: /^Uses/ }).count(), 0);
  await tab.utter();
  await eventually(async () => tab.spoken.at(-1), "echo:In the other one.");
  await tab.status(/The microphone is off/);
  assert.equal(cloud.asked.length, 2);
}

async function reloaded(desk: Desk) {
  const { page, tab, chat } = desk;
  await open(desk, chat);
  await page.reload();
  await page.getByRole("link", { name: /^Uses 127\.0\.0\.1/ }).waitFor();
  await tab.utter();
  await eventually(async () => inputs().at(-1), "echo:After the reload.");
}

async function gone(desk: Desk) {
  const { page, tab, chat } = desk;
  await cloud.stop();
  await open(desk, chat);
  await tab.utter();
  await tab.says("echo:Without the cloud.");
  await page.getByText(/Couldn’t read the reply aloud/).waitFor();
  // Slop Voice remembers for a few seconds that a service was ready.
  await eventually(async () => {
    await page.evaluate(() => window.dispatchEvent(new Event("focus")));
    return page.getByText(/cloud, which you chose to speak, isn’t working right now/).count();
  }, 1);
  await page.goto(`${origin}/manage/?view=voice&chat=${chat}&panel=settings`);
  assert.equal(await page.getByRole("combobox", { name: "Speaks" }).inputValue(), "cloud");
}

async function secret({ page }: Desk) {
  const stored = await page.evaluate(() => JSON.stringify([Object.entries(localStorage), Object.entries(sessionStorage)]));
  assert.match(stored, /synthesis>127/);
  const all = [stored, await page.content(), ...await Promise.all(received)].join("\n");
  assert.match(all, /speech-1/);
  assert.ok(!all.includes(cloud.key), "the key reached the browser");
  assert.ok(!all.includes("slop-voice/key"), "the key's file reached the browser");
}

const steps: Step[] = [
  ["offers another speaking service, and says where words would go", chosen],
  ["sends that service nothing before the user agrees", refused],
  ["speaks with it from then on, in the same conversation", allowed],
  ["says more of the last reply without asking the agent", moreDetail],
  ["leaves other conversations as they were", elsewhere],
  ["remembers the choice over a reload", reloaded],
  ["puts nothing in the place of a service that is down", gone],
  ["never lets the browser have the key", secret],
];

await scenario("a conversation's own voice on a phone", async (t, box) => {
  box.options.voice = { [origin]: voiceOrigin };
  await cloud.start();
  t.after(() => cloud.stop());
  const desk = await Desk.open(t, box);
  desk.proxy.state.voice = await desk.voice.start(heard, { cloud });
  desk.page.on("response", response => {
    // Of all the servers here, only Slop Voice has the key.
    if (response.url().startsWith(voiceOrigin)) received.push(response.text().catch(() => ""));
  });
  desk.page.on("websocket", socket => socket.on("framereceived", ({ payload }) => { received.push(Promise.resolve(payload.toString())); }));
  other = await desk.create("Another");
  desk.chat = await desk.create("Review");
  await follow(t, desk, steps);
});
