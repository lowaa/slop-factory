import assert from "node:assert/strict";
import type { WebSocketRoute } from "playwright";
import { eventually, scenario } from "./fixture.ts";
import { origin, voiceOrigin } from "./gateway.ts";
import { listenIn, talkingMicrophone } from "./slop_voice.ts";
import { Desk } from "./voice_desk.ts";

// Each word of a reply is a note of a fifth of a second, so this one lasts.
const long = "word ".repeat(100).trim();
const heard = [
  long, "And then the tests.", "Cancel the turn.", long, "Fix the bug.", "But change nothing yet.", "Thank you.",
  "Thanks for watching.", "Dismiss that.", "Thanks for watching.", "Send that.", "Yes.",
  "Open the release chat.", "The first one.", "Yes.",
  "Switch to the voice chat.", "The second one.", "Switch to the voice chat.", "Switch to the second one.",
  "Switch to the voice chat.", "The second one.", "The second one.",
  "Switch chats.", "Release planning.", "Switch chats.", "Cancel.", "Stop.",
];

// HandsFree is someone who talks to a page that listens all the time.
class HandsFree {
  readonly desk: Desk;
  // Every request to stop the agent's work, by its turn.
  readonly cancelled: string[] = [];
  // The last sound that Slop Voice sent, and what to send it again on.
  private late?: { frame: Buffer; to: WebSocketRoute };
  // Words that are slow to be written down, and what gives them to the page.
  private slow?: string;
  private writeDown?: () => void;

  private constructor(desk: Desk) {
    this.desk = desk;
    desk.page.on("request", request => {
      if (request.url().endsWith("/StopTurn")) this.cancelled.push(request.postDataBuffer()?.toString("latin1") ?? "");
    });
  }

  static async open(desk: Desk) {
    const user = new HandsFree(desk);
    await desk.page.routeWebSocket(url => url.origin === voiceOrigin.replace("https", "wss"), socket => {
      const server = socket.connectToServer();
      server.onMessage(message => {
        // Nothing else that it sends is as big.
        if (typeof message !== "string" && message.length > 2000) user.late = { frame: message, to: socket };
        if (user.slow && message.includes(user.slow)) {
          user.slow = undefined;
          user.writeDown = () => socket.send(message);
        } else socket.send(message);
      });
    });
    return user;
  }

  get page() {
    return this.desk.page;
  }

  button(name: string | RegExp) {
    return this.page.getByRole("button", { name });
  }

  talk(on: boolean) {
    return this.page.evaluate(talking => window.talk(talking), on);
  }

  // A sentence, long enough to be taken for a whole one.
  async utter() {
    await this.talk(true);
    await this.desk.tab.status("Hearing you");
    await this.desk.tab.sends(1.6);
    await this.talk(false);
  }

  // Two sentences, the second begun before the page has the words of the first.
  async uttersTwo(first: string) {
    this.slow = first;
    await this.utter();
    await this.desk.tab.status("Writing down what you said");
    await eventually(async () => Boolean(this.writeDown), true);
    await this.talk(true);
    await this.desk.tab.status("Hearing you");
    this.writeDown!();
    await this.desk.tab.sends(1.6);
    await this.talk(false);
  }

  // The microphone is off while the settings are open, and back after them.
  async interruptible(how: "off" | "normal") {
    await this.page.getByRole("link", { name: "Voice settings" }).tap();
    await this.page.getByRole("combobox", { name: "Interrupting a reply by talking" }).selectOption(how);
    await this.page.getByRole("link", { name: "Back to talking" }).tap();
    await this.desk.tab.status(/^Listening/);
  }

  audible(yes: boolean) {
    return this.page.waitForFunction(want => window.loudness() > 0.001 === want, yes);
  }

  // Has sound that was on its way arrive only now.
  sendLate() {
    assert.ok(this.late);
    this.late.to.send(this.late.frame);
  }

  async steps() {
    return (await this.desk.stored()).filter(m => /^Step \d+/.test(m.body)).length;
  }

  // Resolves once the agent has got further than it had.
  async further() {
    const before = await this.steps();
    await eventually(async () => await this.steps() > before, true);
  }

  // The turn that is running.
  async turn(): Promise<string | undefined> {
    const { chat } = await this.desk.call("GetChat", { id: this.desk.chat });
    return chat.live ? chat.turnId : undefined;
  }
}

async function begins({ desk, page }: HandsFree) {
  await page.goto(`${origin}/manage/?view=voice&chat=${desk.chat}`);
  await desk.tab.status("The microphone is off.");
  assert.equal(await page.evaluate(() => window.microphonesOpened()), 0);
  await page.getByRole("button", { name: "Start hands-free" }).tap();
  await desk.tab.status(/^Listening$/);
  assert.equal(await desk.tab.microphones(), 1);
}

async function talksOver(user: HandsFree) {
  const { desk, page } = user;
  await user.utter();
  await user.audible(true);
  await desk.setModel("fixture/progress");
  await desk.type("Typed work");
  await desk.tab.says("Step 1.");
  await user.audible(true);
  const turn = await user.turn();
  assert.ok(turn);

  await user.talk(true);
  await desk.tab.status("Hearing you");
  await user.audible(false);
  user.sendLate();
  await user.further();
  assert.equal(await page.evaluate(() => window.loudness()), 0);
  assert.equal(await user.turn(), turn);
  await desk.tab.sends(1.6);
  await user.talk(false);

  // It waits behind the turn, which goes on.
  await user.button("Cancel turn and 1 waiting").waitFor();
  await user.further();
  assert.equal(await page.evaluate(() => window.loudness()), 0);
  assert.equal(await user.turn(), turn);
  assert.deepEqual(user.cancelled, []);
}

async function mutes(user: HandsFree) {
  const { desk } = user;
  await user.button("Mute").tap();
  await desk.tab.status(/^Muted/);
  assert.equal(await desk.tab.microphones(), 0);
  await user.further();
  await user.button("Unmute").tap();
  await desk.tab.status(/^Listening/);
  assert.equal(await desk.tab.microphones(), 1);
  assert.deepEqual(user.cancelled, []);
}

async function cancels(user: HandsFree) {
  const { desk, page } = user;
  const prompts = await desk.prompts();
  await user.utter();
  await page.getByText("The turn was cancelled. What was waiting behind it (1) was dropped too.").waitFor();
  assert.equal(user.cancelled.length, 1);
  await desk.idle();
  assert.deepEqual(await desk.prompts(), prompts);
}

async function neverInterrupted(user: HandsFree) {
  const { desk } = user;
  await desk.setModel("fixture/echo");
  await user.interruptible("off");
  await user.utter();
  await user.audible(true);
  await user.talk(true);
  // Heard by nobody, for twice as long as an interruption takes.
  await desk.tab.sends(1);
  await user.audible(true);
  await desk.tab.status(/can’t be heard until it ends/);
  await user.talk(false);
  await user.button("Stop speaking").tap();
  await user.audible(false);
}

async function goesOn(user: HandsFree) {
  const { desk } = user;
  await user.interruptible("normal");
  await desk.idle();
  await desk.setModel("fixture/hold");
  const tones = await user.page.evaluate(() => window.tones());
  await user.utter();
  await user.button("Cancel turn").waitFor();
  const turn = await user.turn();
  await user.page.waitForFunction(want => window.tones() === want, tones + 1);
  // Words that only fill the silence aren't an answer.
  await desk.tab.announces(/Working on it|Okay, looking into it|I’m on it|Okay, one moment/);
  await user.audible(true);
  await user.utter();
  await user.button("Cancel turn and 1 waiting").waitFor();
  const actions = (await desk.stored()).filter(m => m.role === "user").slice(-2).map(({ body, action }) => [body, action]);
  assert.deepEqual(actions, [["Fix the bug.", "PROMPT_ACTION_SEND"], ["But change nothing yet.", "PROMPT_ACTION_JOIN"]]);
  await desk.call("StopTurn", { id: desk.chat, turnId: turn });
  await desk.idle();
}

async function holdsBack(user: HandsFree) {
  const { desk, page } = user;
  await desk.setModel("fixture/echo");
  const prompts = await desk.prompts();
  await user.utter();
  await page.getByText("Sometimes written down when nobody said it.").waitFor();
  await desk.tab.status(/^Listening/);
  assert.equal(await desk.tab.microphones(), 1);
  assert.deepEqual(await desk.prompts(), prompts);
  await user.button("Send “Thank you.”").tap();
  await eventually(async () => (await desk.prompts()).at(-1), "Thank you.");
  await desk.idle();
}

// What the page says of it must not be taken for the user's.
async function clearsAloud(user: HandsFree) {
  const { desk, page } = user;
  const prompts = await desk.prompts();
  const held = user.button("Send “Thanks for watching.”");
  await user.utter();
  await held.waitFor();
  await user.utter();
  await desk.tab.announces("Cleared.");
  await held.waitFor({ state: "detached" });
  await desk.tab.status(/^Listening$/);
  await user.utter();
  await held.waitFor();
  await user.utter();
  await page.getByRole("heading", { name: "Send this?" }).waitFor();
  await desk.tab.announces("You said: Thanks for watching. Send it?");
  await desk.tab.status("Listening for your answer");
  assert.deepEqual(await desk.prompts(), prompts);
  await user.utter();
  await eventually(async () => (await desk.prompts()).length, prompts.length + 1);
  assert.equal((await desk.prompts()).at(-1), "Thanks for watching.");
  await desk.idle();
}

async function answersAloud(user: HandsFree) {
  const { desk, page } = user;
  await desk.create("Release planning");
  const notes = await desk.create("Release notes");
  await user.interruptible("off");
  await user.utter();
  await page.getByRole("heading", { name: "Which conversation?" }).waitFor();
  await desk.tab.status("Asking. Not listening until the question has been read.");
  const opened = await page.evaluate(() => window.microphonesOpened());
  assert.equal(await desk.tab.microphones(), 1);
  // What is said over the question would use up the answer, if it were heard.
  await user.talk(true);
  await desk.tab.announces("Which one? First, Release notes. Second, Release planning.");
  await user.audible(true);
  await user.talk(false);
  await desk.tab.status("Listening for your answer");
  assert.equal(await page.evaluate(() => window.microphonesOpened()), opened);
  await user.utter();
  await desk.tab.announces("Now in Release notes.");
  assert.equal(new URL(page.url()).searchParams.get("chat"), notes);
  assert.deepEqual(await desk.prompts(notes), []);
  await user.interruptible("normal");
}

async function answersTwice(user: HandsFree) {
  const { desk, page } = user;
  await user.utter();
  await page.getByText("You had just answered a question.").waitFor();
  await desk.tab.status(/^Listening/);
  assert.deepEqual(await desk.prompts(new URL(page.url()).searchParams.get("chat")!), []);
  await user.button("Dismiss “Yes.”").tap();
}

const shown = ({ page }: HandsFree) => new URL(page.url()).searchParams.get("chat")!;

// Their names are the same but for the last word.
async function choosesOfThree(user: HandsFree) {
  const { desk, page } = user;
  const made: string[] = [];
  for (let i = 0; i < 3; i++) {
    /* oxlint-disable no-await-in-loop -- one after another */
    const title = `Voice chat ${["red", "green", "blue"][i]}`;
    made.push(await desk.create(title));
    await page.getByRole("link", { name: /Change conversation$/ }).tap();
    await page.getByRole("link", { name: new RegExp(`^${title}`) }).tap();
    await desk.tab.announces(`Now in ${title}.`);
    await desk.tab.status(/^Listening$/);
    /* oxlint-enable no-await-in-loop */
  }
  assert.equal(new Set(made).size, 3);
  const [first, second, third] = made;
  // The last used comes first, and the open one isn't offered.
  for (const [from, to, ask] of [
    [third, first, () => user.utter()],
    [first, second, () => user.utter()],
    [second, first, () => user.uttersTwo("Switch to the voice chat.")],
  ] as const) {
    /* oxlint-disable no-await-in-loop -- one after another */
    assert.equal(shown(user), from);
    await ask();
    await desk.tab.announces("Which one? First, Voice chat ");
    await desk.tab.status("Listening for your answer");
    await user.utter();
    await desk.tab.announces("Now in Voice chat ");
    assert.equal(shown(user), to);
    /* oxlint-enable no-await-in-loop */
  }
  for (const chat of made) assert.deepEqual(await desk.prompts(chat), []); // oxlint-disable-line no-await-in-loop -- few
}

// Any chat in the list will do, also one that wasn't read out.
async function choosesFromList(user: HandsFree) {
  const { desk, page } = user;
  const panel = () => new URL(page.url()).searchParams.get("panel");
  const asks = async () => {
    await user.utter();
    await desk.tab.announces("Which chat? First, Voice chat ");
    await page.getByRole("heading", { name: "Which conversation?" }).waitFor();
    assert.equal(panel(), "history");
    await desk.tab.status("Listening for your answer");
    assert.equal(await desk.tab.microphones(), 1);
  };
  await asks();
  await page.getByRole("link", { name: /^Release planning/ }).waitFor();
  await user.utter();
  await desk.tab.announces("Now in Release planning.");
  assert.equal(panel(), null);
  const here = shown(user);
  await desk.tab.status(/^Listening$/);
  await asks();
  await user.utter();
  await page.getByRole("link", { name: "Release planning. Change conversation" }).waitFor();
  await desk.tab.status(/^Listening$/);
  assert.deepEqual([shown(user), panel()], [here, null]);
  assert.deepEqual(await desk.prompts(here), []);
}

async function ends(user: HandsFree) {
  const { desk, page } = user;
  await user.utter();
  await page.getByText("Nothing was sent.").waitFor();
  await user.button("End hands-free").tap();
  await desk.tab.status("The microphone is off.");
  assert.equal(await desk.tab.microphones(), 0);
  assert.equal(user.cancelled.length, 1);
}

const steps: [string, (user: HandsFree) => Promise<void>][] = [
  ["listens only once it is started", begins],
  ["falls silent for the user, for good, while the agent works on", talksOver],
  ["lets go of the microphone while muted", mutes],
  ["cancels the turn when those words are said, and no more", cancels],
  ["isn't interrupted where that is turned off", neverInterrupted],
  ["adds what is said before any reply to the same request", goesOn],
  ["shows what nobody may have said, and sends it at a tap", holdsBack],
  ["clears what is held, or sends it after a yes, when told to", clearsAloud],
  ["answers a question aloud, once it has been read", answersAloud],
  ["shows an answer that is said again, and keeps it from the agent", answersTwice],
  ["asks which of those made with the button, and goes to the second", choosesOfThree],
  ["opens the list, asks which over it, and takes a name or a cancel", choosesFromList],
  ["keeps a bare stop from the agent, and ends with the microphone off", ends],
];

await scenario("a hands-free conversation on the Voice page of a phone", async (t, box) => {
  box.options.voice = { [origin]: voiceOrigin };
  const desk = await Desk.open(t, box, [talkingMicrophone, listenIn]);
  desk.proxy.state.voice = await desk.voice.start(heard, { detectors: true });
  desk.chat = await desk.create("Review");
  const user = await HandsFree.open(desk);
  for (const [name, step] of steps) {
    let done = false;
    // oxlint-disable-next-line no-await-in-loop -- each goes on from the last
    await t.test(name, async () => {
      await step(user);
      done = true;
    });
    if (!done) break;
  }
  assert.deepEqual(desk.errors, []);
});
