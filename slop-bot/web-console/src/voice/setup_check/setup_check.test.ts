import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { VoiceBench } from "../../test/voice";
import { SetupCheck } from "./setup_check";
import { steps, type Step } from "./steps";

let b: VoiceBench;
let check: SetupCheck;

const state = () => check.state.snapshot();
const lines = () => state().lines.map(({ text, became }) => [became, text]);
const pass = async (ms: number) => {
  await vi.advanceTimersByTimeAsync(ms);
  await b.settle();
};

// The check at one of its steps, with the microphone on if it needs one.
async function at(name: Step["name"]) {
  while (check.step!.name !== name) check.skip();
  if (name === "listen") return;
  check.desk.startHandsFree();
  await b.connect();
  b.hear();
}

async function open(chat = "7") {
  check = new SetupCheck(b.parts, chat);
  check.start();
  await b.settle();
  await b.connect();
}

beforeEach(async () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "performance"] });
  b = new VoiceBench();
  b.renewAfterMs = 1_000_000; // a stream lasts longer than any step
  await open();
});

afterEach(() => {
  check.stop();
  vi.useRealTimers();
});

test("a reply is followed from the tap to its end", async () => {
  check.play();
  expect(state().sound).toBe("waiting");
  await b.plays();
  expect(state().sound).toBe("playing");
  await b.playsOut();
  expect(state().sound).toBe("over");
  check.next("smooth");
  expect(state()).toMatchObject({ step: 1, sound: undefined, measures: { listen: "smooth" } });
});

test("a reply without a sound in it is noticed at its end", async () => {
  check.play();
  await b.playsOut({ silent: true });
  expect(state().sound).toBe("silent");
});

test("a reply that nothing comes of is noticed, once it ends or takes too long", async () => {
  check.play();
  await b.finishes();
  expect(state().sound).toBe("silent");
  check.play();
  await pass(11_999);
  expect(state().sound).toBe("waiting");
  await pass(1);
  expect(state().sound).toBe("silent");
  // Late is better than never.
  await b.plays();
  expect(state().sound).toBe("playing");
});

test("a sentence is shown as sent, timed and scored, and only numbers of it stay", async () => {
  await at("usual");
  await b.utters("The review found two problems and I have fixed the boat.", [], -21);
  await pass(0);
  expect(lines()).toEqual([["sent", "The review found two problems and I have fixed the boat."]]);
  await b.plays();
  check.next();
  expect(state().lines).toEqual([]);
  expect(state().measures.usual).toEqual({ became: "sent", levelDb: -21, tookMs: undefined, silent: false, score: { words: 11, wrong: 2 } });
  expect(b.chat.sent).toEqual([]);
});

test("the wait for an answer is measured", async () => {
  await at("usual");
  globalThis.dispatchEvent(new CustomEvent("slop-voice-turn", { detail: { input: "hands_free", outcome: "not_spoken" } }));
  expect(state().tookMs).toBeUndefined();
  globalThis.dispatchEvent(new CustomEvent("slop-voice-turn", { detail: { input: "hands_free", outcome: "spoken", overheadMs: 1700 } }));
  check.next();
  expect(state().measures.usual).toMatchObject({ became: "nothing", tookMs: 1700 });
});

test("what is kept back or asked about is told apart from what is sent", async () => {
  await at("usual");
  await b.utters("The review found two problems.", [], -20);
  await pass(0);
  await b.playsOut();
  check.next();
  await b.utters("Leave the kitchen quote as it is until Thursday.", [], -40);
  await pass(0);
  expect(lines()).toEqual([["held", "Leave the kitchen quote as it is until Thursday."]]);
  check.next();
  await b.utters("Ask the plumber for a new price.", [{ words: "plumber", reason: "unclear" }], -20);
  await pass(0);
  expect(lines()).toEqual([["asked", "Ask the plumber for a new price."]]);
  check.next();
  expect(state().measures).toMatchObject({ soft: { became: "held" }, far: { became: "asked" } });
  // Neither is left for the next step.
  expect(check.desk.state.snapshot()).toMatchObject({ held: [], question: undefined });
});

test("counts what is taken for the user while they say nothing, and waits for who is still talking", async () => {
  await at("other");
  check.begin();
  expect(state()).toMatchObject({ wait: "counting", left: 15 });
  await pass(14_000);
  await b.stream.receive({ kind: "heartbeat" });
  await b.starts();
  await pass(1000);
  expect(state()).toMatchObject({ wait: "listening", left: 0 });
  await b.ends();
  await b.written("And now the weather for the weekend.", [], -30);
  await pass(0);
  expect(state().wait).toBe("over");
  check.next();
  expect(state().measures.other).toEqual({ sent: 1, held: 0, levels: [-30] });
});

test("a stop over the reply counts, however many replies it took", async () => {
  await at("stop");
  check.play();
  await b.playsOut();
  expect(state()).toMatchObject({ sound: "over", stopped: false, misses: 1 });
  check.play();
  await b.starts(await b.plays());
  expect(state()).toMatchObject({ sound: "cut", stopped: false });
  await b.ends();
  await b.written("Stop.");
  expect(state().stopped).toBe(true);
  check.next();
  expect(state().measures.stop).toEqual({ worked: true, misses: 1 });
});

test("a reply cut short by something else is a miss, and a stop after it is none", async () => {
  await at("stop");
  check.play();
  await b.starts(await b.plays());
  await b.ends();
  await b.written("Hold on.");
  expect(state().stopped).toBe(false);
  check.play();
  expect(state().misses).toBe(1);
  await b.playsOut();
  await b.utters("Stop.");
  check.next();
  expect(state().measures.stop).toEqual({ worked: false, misses: 2 });
});

test("a reply that is silenced at a tap wasn't talked over", async () => {
  await at("stop");
  check.play();
  await b.plays();
  check.desk.stopSpeaking();
  expect(state().sound).toBe("over");
  await b.utters("Stop.");
  expect(state().stopped).toBe(false);
});

test("a silent reply is no fault of the stop", async () => {
  await at("stop");
  check.play();
  await b.finishes();
  check.next();
  expect(state().measures).toEqual({ listen: "silent" });
});

test("goes to the pretend chat by its name, and is over", async () => {
  await at("switch");
  await b.utters("Switch to the garden chat.");
  await pass(0);
  expect(state()).toMatchObject({ arrived: true, announced: "Now in Garden." });
  check.next();
  expect(state()).toMatchObject({ step: steps.length, measures: { switch: true }, sensitivity: "normal" });
  // Neither the microphone nor the connection is kept for reading the result.
  expect(b.microphones).toBe(0);
  expect(check.desk.state.snapshot()).toMatchObject({ voice: "closed", messages: [] });
  check.again();
  await b.settle();
  await b.connect();
  expect(state()).toMatchObject({ step: 0, measures: {} });
  expect(check.desk.state.snapshot().chat?.title).toBe("Practice");
});

test("hears as the conversation is set, in its own words for replies, and changes nothing of it", async () => {
  check.stop();
  b.settings.change("7", { sensitivity: "low", preset: "status_only", quietHours: "00:00-23:59" });
  b.settings.agree(["somewhere"]);
  await open();
  check.play();
  expect(b.stream.sent.findLast(m => m.kind === "speak")).toMatchObject({ options: { preset: "concise" }, consents: ["somewhere"] });
  await at("stop");
  expect(b.stream.sent).toContainEqual({ kind: "set_sensitivity", sensitivity: "low" });
  check.finish();
  expect(state().sensitivity).toBe("low");
  expect(b.settings.of("7")).toEqual({ sensitivity: "low", preset: "status_only", quietHours: "00:00-23:59" });
});

test("nothing said reaches Console, and no pretend chat can be made or renamed", async () => {
  await at("usual");
  await b.utters("New chat.");
  await pass(0);
  await b.utters("Call this chat Mars.");
  await pass(0);
  expect(check.desk.state.snapshot().chat?.title).toBe("Practice");
  expect([b.chat.sent, b.chat.created, b.chat.renamed, b.chat.opened]).toEqual([[], [], [], []]);
});

test("words that come in after their step was left are dropped", async () => {
  await at("usual");
  await b.starts();
  await b.ends();
  check.next();
  await b.written("The review found two problems.", [], -30);
  expect(state()).toMatchObject({ lines: [], measures: { usual: { became: "nothing" } } });
  expect(JSON.stringify(check.desk.state.snapshot())).not.toContain("review");
  await b.utters("Leave the kitchen quote.", [], -42);
  expect(lines()).toEqual([["sent", "Leave the kitchen quote."]]);
  check.next();
  expect(state().measures.soft).toMatchObject({ levelDb: -42 });
});
