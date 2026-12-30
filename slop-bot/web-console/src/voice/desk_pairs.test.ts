import type { Doubt } from "@slop-factory/voice";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { idle, reply, said, VoiceBench } from "../test/voice";
import { heardOut, LAG_MS, pass } from "../test/voice_clock";
import { VoiceRecord } from "../test/voice_record";
import { VoiceChatError } from "./voice_chat";

// Every state that the page can be in, by everything that can happen in it. What
// comes of each is in pairs/, one file for each state: as it is today, also
// where that is odd. A change there is a change in behaviour.
// `npx vitest run src/voice/desk_pairs.test.ts -u` writes them anew.

const merge: Doubt[] = [{ words: "234", reason: "critical" }];
const misheard: Doubt[] = [{ words: "Cancel", reason: "unclear" }];
const brief = (words: string): Doubt[] => [{ words, reason: "brief" }];
const unclear = (words: string): Doubt[] => [...brief(words), { words, reason: "unclear" }];
const uncertain = () => Promise.reject(new VoiceChatError("unknown", "unreachable"));
const never = () => new Promise<never>(() => {});

type Step = (b: VoiceBench) => unknown;

let visible = true;
function show(shown: boolean) {
  visible = shown;
  document.dispatchEvent(new Event("visibilitychange"));
}

const works = { working: true, turn: "10" };
const atWork: Step = b => b.chat.update(works, [said("10", "Fix it.")]);
const replies: Step = b => b.chat.update({}, [reply("11", "10", "It is fixed.")]);

// The agent is on something that was said here, so its reply is waited for.
async function worksOnMine(b: VoiceBench) {
  if (b.state.hands) await b.utters("Fix it.");
  else await b.say("Fix it.");
  await atWork(b);
}

// A prompt from here has had its reply, which is being read.
async function readsReply(b: VoiceBench) {
  await worksOnMine(b);
  await replies(b);
  b.sounds();
  await b.settle();
}

const states: Record<string, Step> = {
  "button": () => {},
  "button, at work": worksOnMine,
  "button, long at work": async b => { await worksOnMine(b); await pass(b, 3000); },
  "button, holding": b => b.hold(),
  "button, writing down": async b => { await b.hold(); b.desk.release(); },
  "button, reply read": readsReply,
  "button, question read": async b => { await b.say("Merge ticket 234.", merge); b.sounds(); },
  "button, question open": async b => { await b.say("Merge ticket 234.", merge); await heardOut(b); },
  "button, question on screen": async b => { b.chat.answers = [uncertain]; await b.say("Fix it."); },
  "button, which chat": async b => { await b.say("Open the slop chat."); await heardOut(b); },
  "button, whether to cancel": async b => { await worksOnMine(b); await b.say("Cancel the turn.", misheard); },
  "hands-free": b => b.handsFree(),
  "hands-free, at work": async b => { await b.handsFree(); await worksOnMine(b); },
  "hands-free, long at work": async b => { await b.handsFree(); await worksOnMine(b); await pass(b, 3000); },
  "hands-free, sending": async b => { await b.handsFree(); b.chat.answers = [never]; await b.utters("Fix it."); },
  "hands-free, looking for a chat": async b => { await b.handsFree(); b.chat.list = never; await b.utters("Open the planning chat."); },
  "hands-free, talking": async b => { await b.handsFree(); await b.starts(); },
  "hands-free, writing down": async b => { await b.handsFree(); await b.starts(); await b.ends(); },
  "hands-free, half a switch": async b => { await b.handsFree(); await b.utters("Switch to"); },
  "hands-free, reply read": async b => { await b.handsFree(); await readsReply(b); },
  "hands-free, question read": async b => { await b.handsFree(); await b.utters("Merge ticket 234.", merge); b.sounds(); },
  "hands-free, question read, no interrupting": async b => { await b.handsFree(); b.desk.personalise({ sensitivity: "off" }); await b.utters("Merge ticket 234.", merge); b.sounds(); },
  "hands-free, question open": async b => { await b.handsFree(); await b.utters("Merge ticket 234.", merge); await heardOut(b); },
  "hands-free, at work, question read": async b => { await b.handsFree(); await worksOnMine(b); await b.utters("Merge ticket 234.", merge); b.sounds(); },
  "hands-free, at work, question open": async b => { await b.handsFree(); await worksOnMine(b); await b.utters("Merge ticket 234.", merge); await heardOut(b); },
  "hands-free, question on screen": async b => { await b.handsFree(); b.chat.answers = [uncertain]; await b.utters("Fix it."); },
  "hands-free, answering": async b => { await b.handsFree(); await b.utters("Merge ticket 234.", merge); await heardOut(b); await b.starts(); },
  "hands-free, which chat read": async b => { await b.handsFree(); await b.utters("Open the slop chat."); b.sounds(); },
  "hands-free, which chat": async b => { await b.handsFree(); await b.utters("Open the slop chat."); await heardOut(b); },
  "hands-free, which of the list read": async b => { await b.handsFree(); await b.utters("Switch chats."); b.sounds(); },
  "hands-free, which of the list": async b => { await b.handsFree(); await b.utters("Switch chats."); await heardOut(b); },
  "hands-free, held": async b => { await b.handsFree(); await b.utters("Then.", brief("Then.")); await b.utters("So.", brief("So.")); },
  "hands-free, whether to send held": async b => { await b.handsFree(); await b.utters("Then.", brief("Then.")); await b.utters("Send that."); await pass(b, 1000); await heardOut(b); },
  "hands-free, held and a question open": async b => { await b.handsFree(); await b.utters("Then.", brief("Then.")); await b.utters("Merge ticket 234.", merge); await heardOut(b); },
  "hands-free, whether to cancel": async b => { await b.handsFree(); await worksOnMine(b); await b.utters("Cancel the turn.", misheard); },
  "hands-free, whether to cancel, open": async b => { await b.handsFree(); await worksOnMine(b); await b.utters("Cancel.", misheard); await heardOut(b); },
  "hands-free, muted": async b => { await b.handsFree(); b.desk.mute(true); },
  "hands-free, muted, question open": async b => { await b.handsFree(); await b.utters("Merge ticket 234.", merge); await heardOut(b); b.desk.mute(true); },
  "hands-free, elsewhere on the page": async b => { await b.handsFree(); b.desk.setAway(true); },
  "voice lost": async b => { await b.loses(); },
  "voice lost, question open": async b => { await b.say("Merge ticket 234.", merge); await b.loses(); },
  "cut off": async b => { b.chat.give({ kind: "status", status: "reconnecting" }); await pass(b, 10_000); },
  "chat opening": async b => { b.chat.open = never; b.desk.select("8"); },
  "chat missing": async b => { b.chat.openFails = new VoiceChatError("refused", "missing"); b.desk.select("8"); },
};

// What is said, as far as the microphone hears it: the words of what the user is
// in the middle of, or else something new.
const says = (text: string, doubts: Doubt[] = [], speech?: Parameters<VoiceBench["written"]>[3]): Step => async b => {
  const { hands, talk, transcribing } = b.state;
  if (hands?.hearing) await b.ends();
  if (hands?.hearing || transcribing) return b.written(text, doubts, undefined, speech);
  if (hands) return b.isHeard() ? b.utters(text, doubts, undefined, speech) : undefined;
  if (talk === "off") {
    b.desk.press();
    await b.settle();
    if (b.state.talk === "off") return undefined;
    b.hear();
  }
  b.desk.release();
  return b.written(text, doubts, undefined, speech);
};

const held = (b: VoiceBench) => b.state.held.at(-1)?.key ?? 999;

const tapsYes: Step = b => {
  const { command, question, doubtfulCancel } = b.state;
  if (doubtfulCancel) return b.desk.cancelTurn(doubtfulCancel);
  if (command && "choices" in command.ask) return b.desk.pickChat(command.key, command.ask.choices[0].id);
  return command ? b.desk.acceptCommand(command.key) : b.desk.answer(question?.key ?? 999, question?.text ?? "Late.");
};
const tapsNo: Step = b => {
  const { command, question, doubtfulCancel } = b.state;
  if (doubtfulCancel) return b.desk.keepTurn();
  return command ? b.desk.dropCommand(command.key) : b.desk.forget(question?.key ?? 999);
};

const events: Record<string, Step> = {
  "says “Yes”": says("Yes."),
  "says “No”": says("No."),
  "says “Stop”": says("Stop."),
  "says “Cancel”": says("Cancel."),
  "says “Cancel the turn”": says("Cancel the turn."),
  "says “Never mind”": says("Never mind."),
  "says “Start talking”": says("Start talking."),
  "says “Dismiss that”": says("Dismiss that."),
  "says “Dismiss all”": says("Dismiss all."),
  "says “Discard that”": says("Discard that."),
  "says “Discard”, too short to be sure of": says("Discard.", brief("Discard."), 480),
  "says “Delete that”": says("Delete that."),
  "says “Send that”": says("Send that."),
  "says “Send it”": says("Send it."),
  "says “Send”, too short to be sure of": says("Send.", brief("Send."), 480),
  "says “Send”, unclear but sure enough for an answer": says("Send.", unclear("Send."), { speechMs: 480, sureToAnswer: true }),
  "says “Yes”, unclear but sure enough for an answer": says("Yes.", [{ words: "Yes", reason: "unclear" }], { speechMs: 480, sureToAnswer: true }),
  "says “Send”, too unclear": says("Send.", unclear("Send."), { speechMs: 480, sureToAnswer: false }),
  "says “Help”, too short to be sure of": says("Help.", brief("Help."), 480),
  "says “What are we stuck on?”": says("What are we stuck on?"),
  "says “The second one”": says("The second one."),
  "says “Switch to the planning chat”": says("Switch to the planning chat."),
  "says “Switch to”": says("Switch to"),
  "says “Switch chats”": says("Switch chats."),
  "says “More detail”": says("More detail."),
  "says “Run the tests”": says("Run the tests."),
  "says “Merge ticket 99”, in doubt": says("Merge ticket 99.", [{ words: "99", reason: "critical" }]),
  "says “Hm”, too short to be sure of": says("Hm.", brief("Hm.")),
  "makes a sound with no words": says(""),
  "can't be written down": b => b.isntWrittenDown(),
  "presses the button": b => b.desk.press(),
  // Hands-free there is no button.
  "lets go of the button": b => b.state.hands ? undefined : b.desk.release(),
  "slides off the button": b => b.state.hands ? undefined : b.desk.discard(),
  "starts hands-free": b => b.desk.startHandsFree(),
  "ends hands-free": b => b.desk.endHandsFree(),
  "mutes": b => b.desk.mute(true),
  "unmutes": b => b.desk.mute(false),
  "taps yes": tapsYes,
  "taps no": tapsNo,
  "taps Stop speaking": b => b.desk.stopSpeaking(),
  "taps Read aloud": b => b.desk.readAloud("2"),
  "taps Send on what is held": b => b.desk.sendHeld(held(b)),
  "taps Dismiss": b => b.desk.dropHeldWords(held(b)),
  "taps Dismiss all": b => b.desk.dropHeldWords(held(b), true),
  "taps Cancel turn": b => b.desk.cancelTurn({ chat: { id: "7", title: "Review component" }, turn: "10" }),
  "types and sends": b => { b.desk.type("Typed."); b.desk.sendTyped(); },
  "goes to another chat": b => b.page.go("9"),
  "opens the settings": b => b.desk.setAway(true),
  "comes back from the settings": b => b.desk.setAway(false),
  "leaves the page": b => b.desk.leave(),
  "puts the page out of sight": () => show(false),
  "a turn begins": b => b.chat.update({ working: true, turn: "10" }, [said("10", "Fix it.")]),
  "a reply comes": replies,
  "the chat is archived": b => b.chat.update({ archived: true }),
  "the chat is out of reach": b => b.chat.give({ kind: "status", status: "reconnecting" }),
  "the chat is out of reach for 10 s": async b => { b.chat.give({ kind: "status", status: "reconnecting" }); await pass(b, 10_000); },
  "the chat is back": b => b.chat.give({ kind: "status", status: "live" }),
  "what is said ends": b => b.stream.sent.some(m => m.kind === "speak") ? b.finishes() : undefined,
  "what is said fails": b => b.stream.sent.some(m => m.kind === "speak") ? b.finishes(undefined, "failed") : undefined,
  "Slop Voice is lost": b => b.loses(),
  "Slop Voice goes deaf": b => b.goesDeaf(),
  "2 minutes pass": b => pass(b, 120_000),
};

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "performance"] });
  vi.spyOn(document, "hidden", "get").mockImplementation(() => !visible);
  vi.spyOn(Math, "random").mockReturnValue(0);
});
afterEach(() => {
  vi.restoreAllMocks();
  vi.useRealTimers();
});

// What comes of it at once, and in the second after that.
async function outcome(state: Step, event: Step) {
  const b = new VoiceBench();
  b.renewAfterMs = 3_600_000;
  b.chat.add({ id: "8", title: "Slop Voice planning" });
  b.chat.add({ id: "9", title: "Slop Factory review", scope: { kind: "repository", target: "slop-factory" } });
  b.chat.snapshots[7] = { ...b.chat.snapshots[7], chat: idle };
  try {
    await b.enter();
    await state(b);
    await b.settle();
    await vi.advanceTimersByTimeAsync(LAG_MS);
    if (b.state.talk !== "off") b.isHeard(); // a microphone that is on has something to hear
    const record = new VoiceRecord(b);
    await event(b);
    await b.settle();
    const now = record.take();
    await pass(b, 1000);
    const later = record.take();
    return [...now, ...later.map(line => `1 s later, ${line}`)];
  } finally {
    b.desk.leave();
    show(true);
    vi.clearAllTimers();
  }
}

// Those with the same outcome are put together.
async function table(state: Step) {
  const same = new Map<string, string[]>();
  for (const [name, event] of Object.entries(events)) {
    const lines = await outcome(state, event); // oxlint-disable-line no-await-in-loop -- they share a clock
    const key = lines.length ? lines.map(line => `- ${line}\n`).join("") : "- nothing\n";
    same.set(key, [...same.get(key) ?? [], name]);
  }
  return [...same].map(([key, names]) => `## ${names.join("\n## ")}\n\n${key}`).join("\n");
}

it.each(Object.entries(states))("%s", async (name, state) => {
  const file = name.replaceAll(/[, -]+/g, "_");
  await expect(`# ${name}\n\n${await table(state)}`).toMatchFileSnapshot(`pairs/${file}.md`);
});
