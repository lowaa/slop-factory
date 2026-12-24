import assert from "node:assert/strict";
import type { Request, Route } from "playwright";
import { eventually, scenario } from "./fixture.ts";
import { origin, voiceOrigin } from "./gateway.ts";
import { listenIn, talkingMicrophone } from "./slop_voice.ts";
import { Desk, follow, type Step } from "./voice_desk.ts";

// Each word of a reply is a note of a fifth of a second, so this one lasts.
const long = "word ".repeat(100).trim();
const away = /Can’t reach Slop Voice/;
const back = "Connected again. The microphone is off until you turn it on.";

const requestId = (request: Request) => /[0-9a-f]{32}/.exec(request.postDataBuffer()!.toString("latin1"))![0];

// Someone whose phone loses one thing after another.
class Outages {
  readonly desk: Desk;
  // Every request to stop the agent's work.
  cancelled = 0;
  // The connections to Slop Voice so far.
  connections = 0;

  constructor(desk: Desk) {
    this.desk = desk;
    desk.page.on("request", request => { if (request.url().endsWith("/StopTurn")) this.cancelled++; });
    desk.page.on("websocket", socket => { if (socket.url().startsWith(voiceOrigin.replace("https", "wss"))) this.connections++; });
  }

  get page() {
    return this.desk.page;
  }

  get box() {
    return this.page.getByRole("textbox", { name: "Type to Review" });
  }

  button(name: string | RegExp) {
    return this.page.getByRole("button", { name });
  }

  async types(text: string) {
    await this.box.fill(text);
    await this.button("Send").tap();
  }

  audible(yes: boolean) {
    return this.page.waitForFunction(want => window.loudness() > 0.001 === want, yes);
  }

  opened() {
    return this.page.evaluate(() => window.microphonesOpened());
  }

  // What is on screen is what the daemon has, each once and in order.
  async complete() {
    const texts = () => this.page.locator(".voice-messages article").evaluateAll(all => all.map(a => a.querySelector("p")?.textContent ?? "").join("|"));
    const wanted = (await this.desk.stored()).filter(m => ["user", "assistant", "system"].includes(m.role) && m.body).map(m => m.body.split("\n")[0]);
    await eventually(texts, wanted.join("|"));
  }
}

type Act = (user: Outages) => Promise<void>;

async function withoutVoice(user: Outages) {
  const { desk, page } = user;
  await page.goto(`${origin}/manage/?view=voice&chat=${desk.chat}`);
  await desk.tab.status(away);
  await user.types("Typed first.");
  await desk.tab.says("echo:Typed first.");
  await page.getByText("Not spoken").waitFor();
  assert.equal(await desk.tab.talk.count(), 0);
  assert.equal(user.connections, 0);
}

async function getsReady(user: Outages) {
  const { desk, page } = user;
  desk.proxy.state.voice = await desk.voice.start([], { voices: false });
  await desk.tab.status(/isn’t working on the server|getting ready/);
  assert.equal(await desk.tab.talk.count(), 0);
  await desk.voice.stop();
  await desk.voice.start([long, "Go on."], { detectors: true });
  await desk.tab.talk.waitFor();
  await page.getByRole("article").filter({ hasText: "Not spoken" }).getByRole("button", { name: "Read aloud" }).tap();
  await user.audible(true);
  assert.deepEqual(desk.tab.spoken, ["echo:Typed first."]);
  assert.equal(await page.getByText("Not spoken").count(), 0);
  await user.button("Stop speaking").tap();
  await user.audible(false);
  assert.equal(await user.opened(), 0);
}

async function midReply(user: Outages) {
  const { desk, page } = user;
  await page.evaluate(() => window.talk(true));
  await desk.tab.utter();
  await user.audible(true);
  assert.equal(desk.tab.spoken.length, 2);
  await desk.voice.stop();
  await user.audible(false);
  await page.getByText("Not spoken").waitFor();
  await desk.voice.start(["Work through it.", "Half a sen"], { detectors: true });
  await desk.tab.status(back);
  assert.equal(await page.evaluate(() => window.loudness()), 0);
  assert.equal(desk.tab.spoken.length, 2);
  await user.complete();
}

async function midTurn(user: Outages) {
  const { desk, page } = user;
  await desk.setModel("fixture/progress");
  await desk.tab.utter();
  await desk.tab.says("Step 1.");
  const { chat } = await desk.call("GetChat", { id: desk.chat });
  const opened = await user.opened();
  await user.button("Start hands-free").tap();
  await desk.tab.status(/^Hearing you$/);
  await desk.voice.stop();
  await desk.tab.status(/The connection to Slop Voice was lost/);
  assert.equal(await desk.tab.microphones(), 0);
  await user.types("After that, stop.");
  await user.button("Cancel turn and 1 waiting").waitFor();
  await desk.voice.start([], { detectors: true });
  // The agent's progress may be read out by now.
  await desk.tab.status(/^(Connected again|Speaking)\..* microphone is off/);
  // It is the same turn, and still at work.
  const now = await desk.call("GetChat", { id: desk.chat });
  assert.equal(now.chat.turnId, chat.turnId);
  assert.equal(now.chat.live, true);
  assert.equal(await desk.tab.microphones(), 0);
  assert.equal(await user.opened(), opened + 1);
  assert.equal(user.cancelled, 0);
  await user.button("Cancel turn and 1 waiting").tap();
  await desk.idle();
  assert.equal(user.cancelled, 1);
  await desk.setModel("fixture/echo");
  await user.complete();
  await page.evaluate(() => window.talk(false));
}

// The daemon can't be reached, though Slop Voice can.
async function chatAlone(user: Outages) {
  const { desk, page } = user;
  await user.button("Start hands-free").tap();
  await desk.tab.status(/^Listening$/);
  const severed = desk.proxy.chat.sever("echo:Cut here.");
  await desk.type("Cut here.");
  await severed;
  await page.getByText("Reconnecting…").waitFor();
  assert.equal(await desk.tab.microphones(), 1);
  await desk.tab.status(/Can’t reach Slop-bot\./);
  assert.equal(await desk.tab.microphones(), 0);
  desk.proxy.chat.down = false;
  await desk.tab.status(back);
  assert.equal(await desk.tab.microphones(), 0);
  await user.complete();
}

// A phone that suspends the page, and one that has no network for a while.
async function suspended(user: Outages) {
  const { desk, page } = user;
  const phone = await page.context().newCDPSession(page);
  await phone.send("Page.setWebLifecycleState", { state: "frozen" });
  await desk.voice.stop();
  await desk.type("While it slept.");
  await desk.idle();
  await desk.voice.start([], { detectors: true });
  await phone.send("Page.setWebLifecycleState", { state: "active" });
  await desk.tab.status(back);
  await desk.tab.says("echo:While it slept.");
  await page.context().setOffline(true);
  await page.getByText("Offline").first().waitFor();
  await desk.type("While it was away.");
  await desk.idle();
  await page.context().setOffline(false);
  await desk.tab.says("echo:While it was away.");
  await desk.tab.talk.waitFor();
  assert.equal(await desk.tab.microphones(), 0);
  await user.complete();
}

// Has the next prompt go nowhere, and resolves with its ID.
async function strand(user: Outages, text: string) {
  const { page } = user;
  const held = new Promise<string>(done => {
    void page.route("**/SendPrompt", (route: Route) => { done(requestId(route.request())); }, { times: 1 });
  });
  await user.types(text);
  return held;
}

const arrives = (desk: Desk, text: string, id: string) =>
  desk.call("SendPrompt", { id: desk.chat, requestId: id, text, action: "PROMPT_ACTION_SEND" });

async function reloaded(user: Outages) {
  const { desk, page } = user;
  const unsure = page.getByRole("heading", { name: "Your last message may not have arrived" });
  await desk.voice.stop();
  await user.box.waitFor();
  const first = await strand(user, "My private plan.");
  const stored = await page.evaluate(() => JSON.stringify([Object.entries(sessionStorage), Object.entries(localStorage)]));
  assert.ok(stored.includes(first));
  assert.ok(!stored.includes("private"));
  await page.reload();
  await unsure.waitFor();
  assert.equal((await desk.prompts()).includes("My private plan."), false);
  // It was only slow.
  await arrives(desk, "My private plan.", first);
  await unsure.waitFor({ state: "detached" });
  await desk.idle();
  const second = await strand(user, "Another plan.");
  await arrives(desk, "Another plan.", second);
  await desk.idle();
  await page.reload();
  await desk.tab.says("echo:Another plan.");
  await eventually(() => page.evaluate(() => sessionStorage.length), 0);
  assert.equal(await unsure.count(), 0);
  assert.deepEqual((await desk.prompts()).slice(-2), ["My private plan.", "Another plan."]);
}

// The browser can't tell these from a server that is down.
async function turnedAway(user: Outages) {
  const { desk, page } = user;
  await desk.voice.start([], { origins: ["https://elsewhere.example.test"] });
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await desk.tab.status(/need you to sign in again, or not allow this address/);
  await desk.voice.stop();
  await desk.voice.start([], { detectors: true, limits: ["--renew", "2s", "--stream", "6s"] });
  desk.proxy.state.voiceSignIn = true;
  await page.reload();
  await desk.tab.status(away);
  assert.equal(await desk.tab.talk.count(), 0);
  desk.proxy.state.voiceSignIn = false;
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await desk.tab.talk.waitFor();
}

// Not a loss: the next stream takes over with the microphone on.
async function renewed(user: Outages) {
  const { desk } = user;
  await user.button("Start hands-free").tap();
  await desk.tab.status(/^Listening$/);
  const { connections } = user;
  const opened = await user.opened();
  await eventually(async () => user.connections >= connections + 3, true);
  await desk.tab.status(/^Listening$/);
  assert.equal(await desk.tab.microphones(), 1);
  assert.equal(await user.opened(), opened);
  await user.button("End hands-free").tap();
  assert.equal(user.cancelled, 0);
}

const voice: [string, Act][] = [
  ["takes typing while there is no Slop Voice", withoutVoice],
  ["has voice once its models are ready, without a reload", getsReady],
  ["cuts a reply off for good, and connects again", midReply],
  ["lets the agent work on, and leaves the microphone off", midTurn],
];

const page: [string, Act][] = [
  ["turns the microphone off when only the chat is away for long", chatAlone],
  ["catches up after the phone has slept, or had no network", suspended],
  ["finds out after a reload whether a prompt arrived", reloaded],
  ["says what may be wrong when it is turned away", turnedAway],
  ["keeps the microphone on as one stream takes over from another", renewed],
];

const outages = (name: string, acts: [string, Act][], prepare: Act = async () => {}) => scenario(name, async (t, box) => {
  box.options.voice = { [origin]: voiceOrigin };
  const desk = await Desk.open(t, box, [talkingMicrophone, listenIn]);
  desk.chat = await desk.create("Review");
  const user = new Outages(desk);
  await prepare(user);
  await follow(t, desk, acts.map(([act, step]): Step => [act, () => step(user)]));
});

await outages("a Voice page that loses Slop Voice", voice);
await outages("a Voice page that loses the chat, the network or itself", page, async ({ desk }) => {
  desk.proxy.state.voice = await desk.voice.start([], { detectors: true });
  await desk.page.goto(`${origin}/manage/?view=voice&chat=${desk.chat}`);
  await desk.tab.talk.waitFor();
});
