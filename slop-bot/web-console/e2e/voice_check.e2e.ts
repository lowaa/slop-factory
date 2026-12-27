import assert from "node:assert/strict";
import { eventually, scenario } from "./fixture.ts";
import { origin, voiceOrigin } from "./gateway.ts";
import { listenIn, talkingMicrophone } from "./slop_voice.ts";
import { Desk, follow, type Step } from "./voice_desk.ts";

// Slop Voice's test build says each word of a reply as a note of a fifth of a
// second, and writes down these, whatever is said.
const heard = [
  "The review found two problems, and I have fixed them both.", "Leave the kitchen quote as it is.", "Ask the plumber for a new price.",
  "And now the weather for the weekend.", "Stop.", "Switch to the garden chat.",
];

const audible = ({ page }: Desk, yes: boolean) => page.waitForFunction(want => window.loudness() > 0.001 === want, yes);
const tap = ({ page }: Desk, name: string) => page.getByRole("button", { name, exact: true }).tap();
const title = ({ page }: Desk, name: string) => page.getByRole("heading", { name, exact: true }).waitFor();

// A sentence, begun only once the page is silent: people wait for it to end.
async function utter(desk: Desk, over = false) {
  const { page, tab } = desk;
  if (!over) await audible(desk, false);
  await page.evaluate(() => window.talk(true));
  await tab.sends(1.6);
  await page.evaluate(() => window.talk(false));
}

const shows = ({ page }: Desk, words: string) => page.getByRole("list", { name: "What was heard" }).getByText(`“${words}”`).waitFor();

async function opens(desk: Desk) {
  const { page } = desk;
  await page.goto(`${origin}/manage/?view=voice&chat=${desk.chat}&panel=settings`);
  await page.getByRole("link", { name: "Check my setup" }).tap();
  await title(desk, "Listen");
}

async function listens(desk: Desk) {
  await opens(desk);
  await tap(desk, "Play");
  await audible(desk, true);
  await desk.page.getByText("How did it sound?").waitFor();
  await audible(desk, false);
  await tap(desk, "Smooth");
}

async function talks(desk: Desk) {
  const { tab } = desk;
  await title(desk, "Talk as usual");
  assert.equal(await tab.microphones(), 0);
  await tap(desk, "Start the microphone");
  for (const [i, name] of ["Talk as usual", "Talk softly", "From further away"].entries()) {
    /* oxlint-disable no-await-in-loop -- one step after another */
    await title(desk, name);
    await tab.status(/^Listening$/);
    await utter(desk);
    await shows(desk, heard[i]);
    await audible(desk, true);
    await desk.page.getByText(/^You waited \d+\.\d s for the answer\.$/).waitFor();
    await audible(desk, false);
    await tap(desk, "Next");
    /* oxlint-enable no-await-in-loop */
  }
}

async function staysSilent(desk: Desk) {
  await title(desk, "Say nothing");
  await tap(desk, "Begin");
  await desk.tab.status("Nothing was sent.");
  await tap(desk, "Next");
}

async function overhears(desk: Desk) {
  await title(desk, "Other people talking");
  await tap(desk, "Begin");
  await utter(desk);
  await desk.tab.status("This was taken for you:");
  await shows(desk, heard[3]);
  await audible(desk, false);
  await tap(desk, "Next");
}

async function stops(desk: Desk) {
  await title(desk, "Interrupt a reply");
  await tap(desk, "Play");
  await audible(desk, true);
  await desk.tab.status("Now say “Stop”.");
  await utter(desk, true);
  await desk.tab.status("“Stop” worked.");
  await audible(desk, false);
  await tap(desk, "Next");
}

async function switches(desk: Desk) {
  await title(desk, "Switch chats");
  await utter(desk);
  await desk.tab.status("You are in Garden now.");
  await tap(desk, "See the result");
}

async function concludes(desk: Desk) {
  const { page, tab } = desk;
  await title(desk, "One thing to improve");
  await page.getByText(/Somebody else was taken for you, once/).waitFor();
  assert.equal(await page.locator(".setup-check-findings [data-good=true]").count(), 8);
  assert.equal(await tab.microphones(), 0);
  const kept = await page.evaluate(() => JSON.stringify([localStorage, sessionStorage]) + document.body.textContent);
  for (const words of heard) assert.ok(!kept.includes(words), words);
  assert.deepEqual(await desk.stored(), []);
  await page.getByRole("link", { name: "Back to talking" }).tap();
  await tab.status("The microphone is off.");
}

const steps: Step[] = [
  ["plays a reply", listens], ["hears each sentence and answers it", talks], ["sends nothing when nothing is said", staysSilent],
  ["shows what was taken for the user", overhears], ["is silenced by a stop", stops], ["switches to the other pretend chat", switches],
  ["says what to do, and has kept and sent nothing", concludes],
];

await scenario("someone new checks their setup at their own pace", async (t, box) => {
  box.options.voice = { [origin]: voiceOrigin };
  const desk = await Desk.open(t, box, [talkingMicrophone, listenIn]);
  const asked: string[] = [];
  desk.page.on("request", request => { if (/\/(SendPrompt|CreateChat|UpdateChat|StopTurn)$/.test(request.url())) asked.push(request.url()); });
  desk.chat = await desk.create("Untouched");
  desk.proxy.state.voice = await desk.voice.start(heard, { detectors: true });
  await follow(t, desk, steps);
  assert.deepEqual(asked, []);
});

// The page is told that the reply was said, and never gets a sound of it.
await scenario("a reply that stays silent is noticed", async (t, box) => {
  box.options.voice = { [origin]: voiceOrigin };
  const desk = await Desk.open(t, box, [talkingMicrophone, listenIn]);
  let dropped = 0;
  await desk.page.routeWebSocket(url => url.origin === voiceOrigin.replace("https", "wss"), socket => {
    const server = socket.connectToServer();
    server.onMessage(message => {
      // Nothing else that it sends is as big.
      if (message.length > 2000) dropped++;
      else socket.send(message);
    });
  });
  desk.chat = await desk.create("Untouched");
  desk.proxy.state.voice = await desk.voice.start([], { detectors: true });
  await opens(desk);
  await tap(desk, "Play");
  await desk.tab.status(/^No sound has come/);
  await eventually(async () => dropped > 0, true);
  assert.equal(await desk.page.getByRole("button", { name: "Smooth" }).count(), 0);
  await tap(desk, "Next");
  for (let i = 0; i < 7; i++) await tap(desk, "Skip this step"); // oxlint-disable-line no-await-in-loop -- one step after another
  await title(desk, "One thing to improve");
  await desk.page.getByText(/A reply stayed silent/).waitFor();
});
