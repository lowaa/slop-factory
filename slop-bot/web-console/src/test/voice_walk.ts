import { vi } from "vitest";
import { StreamError, type Doubt } from "@slop-factory/voice";
import type { TestStream } from "@slop-factory/voice/testing";
import { openQuestion, type DeskState } from "../voice/desk";
import { VoiceChatError, type ChatState, type Prompt, type VoiceMessage } from "../voice/voice_chat";
import { idle, VoiceBench } from "./voice";
import { LAG_MS, pass } from "./voice_clock";
import { VoiceRecord } from "./voice_record";

// dice gives the same numbers in [0, 1) for the same seed (mulberry32).
function dice(seed: number) {
  let a = seed;
  return () => {
    a = (a + 0x6d2b79f5) | 0;
    let t = Math.imul(a ^ (a >>> 15), 1 | a);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 2 ** 32;
  };
}

// Something said, from its beginning until it is written down.
interface Saying {
  utterance: number;
  chat: string;
  // The question that it can answer, by its words.
  answers?: string;
  // It was begun as a question was read, when only "stop" counts.
  over: boolean;
  // What was heard is the page itself.
  echo?: string;
  // What it is, if that isn't left to chance.
  words?: Words;
}

interface Words {
  text: string;
  doubts: Doubt[];
  levelDb?: number;
}

// Much quieter than the user is, in dB.
const quiet = -60;

// Something for the agent, told by the number in it.
interface Work {
  chat: string;
  needsYes: boolean;
  // Nobody may have meant it, so that it is only held.
  stray: boolean;
  // It came right after a command with a chat's name in it, and so may be taken
  // for more of that, and be dropped with it (#478).
  named: boolean;
  // It was written down after the user had gone elsewhere, and they haven't
  // been back since.
  moved: boolean;
  // It was among what is held or wasn't sent.
  shown: boolean;
  // The user was told what became of it, or said so themselves.
  settled: boolean;
}

// The far end of a stream to Slop Voice.
class Ears {
  readonly stream: TestStream;
  ready = false;
  utterances = 0;
  hearing?: Saying;
  readonly saying: Saying[] = [];
  // What is still to be heard, in order.
  readonly aloud = new Map<string, { text: string; asks: boolean }>();
  private read = 0;
  private samples = 0;
  // What a hold of the button is, from its beginning.
  private held?: Omit<Saying, "utterance">;

  constructor(stream: TestStream) {
    this.stream = stream;
  }

  // catchUp takes in what the page has sent. now: what a hold that begins is.
  catchUp(now: () => Omit<Saying, "utterance">) {
    for (const message of this.stream.sent.slice(this.read)) {
      if (message.kind === "speak") this.aloud.set(message.playbackId, { text: message.text, asks: message.source === "announcement" && message.text.startsWith("You said: ") && message.text.endsWith("?") });
      else if (message.kind === "stop_playback") this.aloud.delete(message.playbackId);
      else if (message.kind === "input_audio") {
        this.samples += message.pcm.length / 2;
        this.held ??= now();
      } else if (message.kind === "end_of_input" || message.kind === "discard_input") this.over(message.kind);
    }
    this.read = this.stream.sent.length;
  }

  private over(how: "end_of_input" | "discard_input") {
    if (this.stream.mode === "push_to_talk" && this.held) {
      this.utterances++;
      if (how === "end_of_input") this.saying.push({ ...this.held, utterance: this.utterances });
    }
    this.held = undefined;
    this.hearing = undefined;
  }

  // confirm lets the page send more, as it holds back what isn't confirmed.
  confirm() {
    return this.stream.receive({ kind: "input_progress", receivedSamples: this.samples });
  }
}

const numbers = (text: string) => text.match(/\d{3,}/g) ?? [];
const names = ["Slop Voice planning", "Slop Factory review", "Long job", "Tea"];
const commands = ["Switch to the planning chat.", "Open the slop chat.", "Switch to another chat.", "Switch to the tea chat.", "Switch to long joke.", "Go back.", "New chat.",
  "Switch chats.", "Which chat is this?", "Call this chat Garden.", "Change the name back.", "Switch to", "Switch to the"];
const answers = ["Yes.", "Yes.", "Yes.", "No.", "The first one.", "The second one.", "Tea.", "Send it."];
const orders = ["Stop.", "Cancel.", "Cancel the turn.", "Start talking.", "Dismiss that.", "Dismiss all.", "Send that.", "More detail."];
const agrees = /^(yes|send it|send that)\.$/i;

const uncalled = ({ voice }: DeskState) => voice !== "open" && voice !== "opening";

// What the state's types allow, and must never be.
const impossible: [string, (state: DeskState) => boolean][] = [
  ["a reply is read, and nothing is said", ({ reading, speaking }) => reading && !speaking],
  ["something is said without a call", ({ speaking, voice }) => speaking && voice !== "open"],
  ["hands-free without a call", state => !!state.hands && uncalled(state)],
  ["the microphone is on without a call", state => state.talk !== "off" && uncalled(state)],
  ["the user is heard while muted", ({ hands }) => !!hands?.muted && hands.hearing],
];

// The page reads it out without the end mark.
const spokenAs = (text: string) => text.trim().replace(/[.!?]+$/, "");

const wrong = (what: string) => new Error(what);

// How likely something is, what it is, and how it is done.
type Option = [weight: number, what: string, act: () => unknown];

// VoiceWalk is a user, an agent and a Slop Voice that do whatever comes up, by
// the seed, and it says when what comes of it is something that must never be.
export class VoiceWalk {
  readonly bench = new VoiceBench();
  // Each step, and all that came out of the desk at it.
  readonly log: string[] = [];
  private readonly roll: () => number;
  private readonly record: VoiceRecord;
  private readonly ears = new Map<TestStream, Ears>();
  private readonly work = new Map<string, Work>();
  private readonly approved = new Set<string>();
  private readonly sentAs = new Map<string, string>();
  private readonly wrongs: string[] = [];
  // What came back through the microphone. The user may have said over a reply
  // what it says itself, so that is sent.
  private readonly echoed = new Set<string>();
  private readonly turns = new Map<string, { turn?: string; queued: string[] }>();
  // How much of its chat each listener was given.
  private readonly given = new Map<object, number>();
  private readonly requests = new Map<string, string>();
  // The answers to prompts that are still on their way back.
  private readonly slow: (() => void)[] = [];
  private listed = 0;
  private numbered = 100;
  private messages = 100;
  // What is said in the same breath as a command goes with it.
  private naming = false;
  private wroteAt = 0;
  private both = false;
  // What was written down last was said hands-free.
  private free = false;
  private away = false;
  private calm = false;

  constructor(seed: number) {
    this.roll = dice(seed);
    vi.spyOn(Math, "random").mockImplementation(this.roll);
    const { bench } = this;
    bench.renewAfterMs = 600_000;
    names.forEach((title, i) => bench.chat.add({ id: String(40 + i), title, activity: `2026-01-01T1${i}:00:00Z` }));
    bench.chat.send = prompt => this.send(prompt);
    bench.chat.cancel = (chat, turn) => this.cancel(chat, turn);
    this.record = new VoiceRecord(bench);
    // A command in doubt may be gone again before anyone sees it (#478).
    bench.desk.state.subscribe(() => { this.settle(bench.state.command?.text); });
  }

  private one<T>(all: readonly T[]) {
    return all[Math.floor(this.roll() * all.length)];
  }

  private chance(of: number) {
    return !this.calm && this.roll() < of;
  }

  // The daemon.

  private send(prompt: Prompt) {
    const { chat } = this.bench;
    chat.sent.push(prompt);
    this.checkSent(prompt);
    const known = this.requests.get(prompt.requestId);
    if (!known && this.chance(0.04)) return Promise.reject(new VoiceChatError("refused", "busy"));
    if (this.chance(0.04)) return Promise.reject(new VoiceChatError("unknown", "unreachable"));
    const message = known ?? this.accept(prompt);
    if (this.chance(0.05)) return Promise.reject(new VoiceChatError("unknown", "unreachable"));
    if (this.chance(0.2)) return new Promise<{ message: string }>(resolve => { this.slow.push(() => resolve({ message })); });
    return Promise.resolve({ message });
  }

  private accept({ chat, text, requestId, ...prompt }: Prompt) {
    const id = String(++this.messages);
    this.requests.set(requestId, id);
    const at = this.turnsOf(chat);
    if (prompt.action !== "join") {
      if (at.turn) at.queued.push(id);
      else at.turn = id;
    }
    this.add(chat, { id, role: "user", text, requestId, sentAt: idle.created, turn: prompt.action === "join" ? prompt.turn : id });
    return id;
  }

  private turnsOf(chat: string) {
    const at = this.turns.get(chat) ?? { queued: [] };
    this.turns.set(chat, at);
    return at;
  }

  private add(id: string, ...messages: VoiceMessage[]) {
    const { chat: bench } = this.bench;
    const { turn, queued } = this.turnsOf(id);
    const was = bench.snapshots[id];
    const chat: ChatState = { ...was.chat, working: !!turn, turn, queued: [...queued], resumable: true, activity: String(this.messages) };
    const all = [...was.messages, ...messages];
    bench.snapshots[id] = { chat, messages: all, cursor: all.at(-1)?.id ?? "0" };
    bench.recent = bench.recent.map(one => one.id === id ? chat : one);
  }

  private cancel(chat: string, turn: string) {
    this.bench.chat.cancelled.push({ chat, turn });
    const at = this.turnsOf(chat);
    if (at.turn !== turn) return Promise.resolve("not_running" as const);
    this.turns.set(chat, { queued: [] });
    this.add(chat);
    return Promise.resolve("cancelled" as const);
  }

  // tell gives the page what is new in the chats that it follows.
  private tell() {
    for (const listener of this.bench.chat.listeners.slice()) {
      const snapshot = this.bench.chat.snapshots[listener.chat];
      const from = this.given.get(listener) ?? snapshot.messages.findIndex(({ id }) => id === listener.cursor) + 1;
      this.given.set(listener, snapshot.messages.length);
      listener.listen({ kind: "update", ...snapshot, messages: snapshot.messages.slice(from) });
    }
  }

  // What must always hold.

  // checkSent only notes what is wrong, as the desk takes what its daemon
  // throws for a failure to send.
  private checkSent({ chat, text, requestId }: Prompt) {
    for (const number of numbers(text)) {
      const work = this.work.get(number);
      if (!work) continue;
      const before = this.sentAs.get(number);
      if (before !== undefined && before !== requestId && this.requests.has(before) && !this.echoed.has(number)) this.wrongs.push(`${number} is sent twice`);
      this.sentAs.set(number, requestId);
      if (work.chat !== chat) this.wrongs.push(`${number} is sent to ${chat}, and was said to ${work.chat}`);
      if ((work.needsYes || work.moved) && !this.approved.has(number)) this.wrongs.push(`${number} is sent without a yes`);
    }
  }

  private checkState() {
    const { state } = this.bench;
    if (this.wrongs.length) throw wrong(this.wrongs.join(", and "));
    for (const [what, is] of impossible) if (is(state)) throw wrong(what);
    // A call that was lost took what it was saying with it.
    for (const { text, asks } of state.voice === "open" ? this.current?.aloud.values() ?? [] : []) {
      // One that was talked over as the user went elsewhere may be read twice (#477).
      if (asks && ![state.command, state.question].some(open => open && text.includes(spokenAs(open.text)))) throw wrong(`it reads a question that isn’t open: ${text}`);
    }
    // It may ask both of what was said hands-free, which stays so after that (#475).
    const both = !!state.question && !!state.doubtfulCancel;
    if (both && !this.free && !this.both) throw wrong("it asks two things at once");
    this.both = both;
    this.checkHeard();
  }

  // checkHeard: a hands-free user is heard, or something that ends keeps them
  // from it, or the page asks what can't be answered aloud.
  private checkHeard() {
    const { state } = this.bench;
    const { hands, talk, chat, voice, readiness, doubtfulCancel } = state;
    const open = openQuestion(state);
    if (!hands || !chat || voice !== "open" || hands.muted || this.away || readiness?.status !== "ready") return;
    // A question beside a doubtful cancel is #475.
    if (doubtfulCancel || (open && !open.aloud) || this.current?.aloud.size) return;
    if (talk === "off" || talk === "paused") throw wrong(`the microphone is ${talk}, and nothing ends that`);
  }

  // checkKept: all that was said for the agent was sent, or is where the user can
  // find it, or they were told.
  private checkKept() {
    const { state: { held, unsent }, chat, transport } = this.bench;
    const aloud = transport.streams.flatMap(({ sent }) => sent.flatMap(m => m.kind === "speak" && m.source === "announcement" && !m.text.startsWith("You said: ") ? [m] : []));
    const kept = new Set([...held, ...unsent, ...aloud, ...chat.renamed.map(({ title: text }) => ({ text }))].flatMap(({ text }) => numbers(text)));
    for (const [number, { settled, named, shown }] of this.work) {
      // The oldest of what wasn't sent makes way for the newest.
      if (shown && unsent.length === 20) continue;
      if (!settled && !named && !kept.has(number) && !this.sentAs.has(number)) throw wrong(`${number} is lost without a word`);
    }
  }

  // The user.

  private get current() {
    // A new stream takes over only once nothing is said on the old one.
    const speaks = [...this.ears.values()].find(({ stream, aloud }) => aloud.size && !stream.signal.aborted);
    return speaks ?? this.ears.get(this.bench.stream);
  }

  private get open() {
    return openQuestion(this.bench.state)?.text;
  }

  private approve(text: string | undefined) {
    for (const number of numbers(text ?? "")) this.approved.add(number);
  }

  private settle(text: string | undefined) {
    for (const number of numbers(text ?? "")) {
      const work = this.work.get(number);
      if (work) work.settled = true;
    }
  }

  // words are what the user says. Over a question it is an answer more often.
  private words(over: boolean): Words {
    const kind = this.roll() * (over ? 0.5 : 1);
    if (kind < 0.3) return { text: this.one(answers), doubts: [] };
    if (kind < 0.4) return { text: this.one(orders), doubts: [] };
    if (kind < 0.55) return { text: this.one(commands), doubts: [] };
    if (kind < 0.6) return { text: "", doubts: [] };
    if (kind < 0.75) return this.merge();
    if (kind >= 0.88) return this.check();
    const number = String(++this.numbered);
    if (kind < 0.8) return { text: `Part ${number}.`, doubts: [{ words: number, reason: "brief" }] };
    if (kind < 0.84) return { text: `Thank you ${number}.`, doubts: [{ words: number, reason: "made_up" }] };
    return { text: `Far away ${number}.`, doubts: [], levelDb: quiet };
  }

  private merge(): Words {
    const number = String(++this.numbered);
    return { text: `Merge ticket ${number}.`, doubts: [{ words: number, reason: "critical" }] };
  }

  private check(): Words {
    return { text: `Check part ${++this.numbered}.`, doubts: [], levelDb: -20 };
  }

  private begun(what: Pick<Saying, "echo" | "words"> = {}): Omit<Saying, "utterance"> {
    const { chat, speaking, hands } = this.bench.state;
    return { chat: chat?.id ?? "", answers: hands && speaking ? undefined : this.open, over: !!hands && speaking && !!this.open, ...what };
  }

  // write has the oldest of what was said written down.
  private async write(ears: Ears, all = ears.saying[0].words ?? this.words(ears.saying[0].over)) {
    const saying = ears.saying.shift()!;
    const { utterance, chat, answers: question, over, echo } = saying;
    const { text, doubts, levelDb } = echo === undefined ? all : { text: echo, doubts: [], levelDb: -20 };
    const asked = this.open;
    this.free = ears.stream.mode === "hands_free";
    if (echo === undefined) this.meant(saying, { text, doubts, levelDb });
    else for (const number of numbers(echo)) this.echoed.add(number);
    const { notice } = this.bench.state;
    this.told(`${chat} says “${text}”`);
    await ears.stream.receive({ kind: "transcript", utterance, text, final: true, doubts, levelDb, speechMs: 900 });
    await this.bench.settle();
    const now = this.bench.state;
    // An answer, even if it was none.
    if (now.notice && (now.notice !== notice || question !== undefined)) this.settle(text);
    if ((question !== undefined || over) && this.open !== asked) this.settle(asked);
    // It is told of only if the question is still there (#479).
    if (over && !now.sending && !numbers(text).some(number => this.sentAs.has(number))) this.settle(text);
  }

  // meant is what the user's own words are, whatever the page makes of them.
  private meant({ chat, answers: question }: Saying, { text, doubts, levelDb }: Words) {
    const reasons = doubts.map(({ reason }) => reason);
    const moved = this.bench.state.chat?.id !== chat;
    for (const number of numbers(text)) {
      this.work.set(number, {
        chat, moved, named: this.free && this.naming, shown: false, settled: false,
        needsYes: reasons.some(reason => reason !== "brief"), stray: levelDb === quiet || reasons.some(reason => reason !== "critical"),
      });
    }
    if (question !== undefined && question === this.open && agrees.test(text)) this.approve(question);
    if (commands.includes(text)) this.naming = this.free && /^(?:switch|open|call) /i.test(text);
    this.wroteAt = performance.now();
  }

  private told(what: string) {
    this.log.push(`# ${what}`);
  }

  private async begins(ears: Ears, what?: Pick<Saying, "echo" | "words">) {
    const saying = { ...this.begun(what), utterance: ++ears.utterances };
    // The question falls silent at the first of what is said over it in one go.
    saying.over ||= !!this.open && !!ears.saying.at(-1)?.over;
    ears.hearing = saying;
    await ears.stream.receive({ kind: "speech_started", utterance: saying.utterance });
  }

  private async ends(ears: Ears) {
    const saying = ears.hearing!;
    ears.hearing = undefined;
    ears.saying.push(saying);
    await ears.stream.receive({ kind: "turn_ended", utterance: saying.utterance, lastSpeechSample: undefined });
  }

  // goesOn is more said after each pause, before any of it is written down. The
  // last of it waits behind the question about the first.
  private async goesOn(ears: Ears) {
    const all = [this.merge(), { text: "Which chat is this?", doubts: [] }, this.check()];
    for (const words of all) {
      await this.begins(ears, { words }); // oxlint-disable-line no-await-in-loop -- one after another
      await this.ends(ears); // oxlint-disable-line no-await-in-loop -- as above
    }
  }

  // options are all that can happen now.
  private options(): Option[] {
    const all = this.elsewhere();
    if (!this.away) all.push(...this.typing(), ...this.talking(), ...this.asking(), ...this.held(), ...this.writing());
    if (!this.away && this.current?.ready && this.bench.state.voice === "open") all.push(...this.heard(this.current));
    return all;
  }

  private elsewhere(): Option[] {
    const { bench } = this;
    const { desk, state } = bench;
    return [
      [2, "a while passes", () => pass(bench, this.one([500, 1000, 3000, 20_000]))],
      [0.3, "two minutes pass", () => pass(bench, 121_000)],
      [0.6, "goes to another chat", () => {
        bench.page.go(this.one(bench.chat.recent).id);
        this.away = false;
        desk.setAway(false); // it takes the place of the list or the settings
      }],
      [0.3, "taps Stop speaking", () => desk.stopSpeaking()],
      [0.2, "leaves the page, and is back", () => {
        const { id } = state.chat ?? idle;
        desk.leave();
        this.away = false;
        desk.enter(bench.page);
        desk.select(id);
        desk.setAway(false);
      }],
      [0.3, this.away ? "comes back from the settings" : "opens the settings", () => {
        this.away = !this.away;
        desk.setAway(this.away);
      }],
    ];
  }

  private typing(): Option[] {
    const { desk, state: { chat, messages, following } } = this.bench;
    if (!chat) return [];
    const all: Option[] = [[0.4, "types", () => {
      const number = String(++this.numbered);
      this.work.set(number, { chat: chat.id, needsYes: false, stray: false, named: false, moved: false, shown: false, settled: following !== "live" });
      desk.type(`Typed ${number}.`);
      desk.sendTyped();
    }]];
    const { turn } = this.turnsOf(chat.id);
    if (turn && chat.turn === turn) all.push([0.3, "taps Cancel turn", () => desk.cancelTurn({ chat, turn })]);
    if (messages.length) all.push([0.2, "taps Read aloud", () => desk.readAloud(messages.at(-1)!.id)]);
    return all;
  }

  private talking(): Option[] {
    const { bench } = this;
    const { desk, state: { hands, talk } } = bench;
    if (hands) {
      return [[0.3, "ends hands-free", () => desk.endHandsFree()], [hands.muted ? 2 : 0.3, hands.muted ? "unmutes" : "mutes", () => desk.mute(!hands.muted)]];
    }
    if (talk !== "off") return [[8, "lets go of the button", () => desk.release()], [0.5, "slides off the button", () => desk.discard()]];
    return [[4, "presses the button", async () => {
      desk.press();
      await bench.settle();
      if (bench.state.talk !== "off") bench.hear();
    }], [3, "starts hands-free", () => desk.startHandsFree()]];
  }

  private asking(): Option[] {
    const { desk, state: { command, question, doubtfulCancel } } = this.bench;
    const all: Option[] = [];
    if (doubtfulCancel) {
      all.push([2, "says yes to the cancel on screen", () => desk.cancelTurn(doubtfulCancel)], [2, "says no to the cancel on screen", () => desk.keepTurn()]);
    }
    if (command) {
      all.push([1, "says yes on screen", () => {
        if ("choices" in command.ask && command.ask.choices.length) desk.pickChat(command.key, this.one(command.ask.choices).id);
        else {
          this.approve(command.text);
          desk.acceptCommand(command.key);
        }
      }], [1, "says no on screen", () => desk.dropCommand(command.key)]);
    } else if (question) {
      all.push([1, "says yes on screen", () => {
        this.approve(question.text);
        desk.answer(question.key, question.text);
      }], [1, "says no on screen", () => {
        this.settle(question.text);
        desk.forget(question.key);
      }]);
    }
    return all;
  }

  private held(): Option[] {
    const { desk, state: { held, unsent } } = this.bench;
    const one = this.one([...held, ...unsent]);
    const all: Option[] = [];
    if (one) {
      all.push([0.7, `sends what was held: ${one.text}`, () => {
        this.approve(one.text);
        this.settle(one.text);
        desk.sendHeld(one.key);
      }]);
    }
    if (held.length) all.push([0.5, "dismisses what is held", () => desk.dropHeldWords(held.at(-1)!.key, this.roll() < 0.3)]);
    return all;
  }

  private writing(): Option[] {
    return [...this.ears.values()].filter(({ saying, stream, ready }) => saying.length && ready && !stream.signal.aborted).flatMap(ears => [
      [6, "is written down", () => this.write(ears)],
      [0.3, "can't be written down", () => ears.stream.receive({ kind: "input_failed", utterance: ears.saying.shift()!.utterance, reason: "failed" })],
    ]);
  }

  // heard is what Slop Voice may say of an open connection.
  private heard(ears: Ears): Option[] {
    const { bench } = this;
    const all: Option[] = [[0.2, "Slop Voice is lost", () => {
      ears.ready = false;
      return ears.stream.receive(new StreamError("lost", "gone"));
    }]];
    const [first] = ears.aloud;
    if (first) {
      const [playbackId] = first;
      const over = (reason: "finished" | "failed") => () => {
        ears.aloud.delete(playbackId);
        return bench.finishes(playbackId, reason);
      };
      all.push([4, "it is heard to its end", over("finished")], [0.2, "it can't be said", over("failed")]);
      all.push([1, "it is prepared", () => ears.stream.receive({ kind: "speech_prepared", playbackId, speechClass: this.one(["milestone", "none", "warning"] as const), fallback: "" })]);
      all.push([1, "it begins to be heard", () => bench.speakers.at(-1)!.onAudible(playbackId, 0)]);
    }
    const { hands } = bench.state;
    if (hands?.hearing && ears.hearing) all.push([8, "stops talking", () => this.ends(ears)]);
    else if (hands && bench.isHeard()) {
      all.push([first?.[1].asks ? 12 : 5, "begins to talk", () => this.begins(ears)]);
      all.push([2, "says several things in one go", () => this.goesOn(ears)]);
      const said = first?.[1].text;
      if (said) all.push([1.5, "the page hears itself", () => this.begins(ears, { echo: said.split(/(?<=[.?]) /).at(-1)!.replace("?", ".") })]);
    }
    return all;
  }

  // The agent, whatever the user does.
  private async agent() {
    const { bench } = this;
    if (this.calm || this.roll() < 0.3) for (const answer of this.slow.splice(0)) answer();
    const at = [...this.turns].filter(([, { turn }]) => turn);
    if (at.length && this.roll() < 0.25) {
      const [chat, { turn, queued }] = this.one(at);
      const id = String(++this.messages);
      const goesOn = this.roll() < 0.3;
      if (!goesOn) this.turns.set(chat, { turn: queued[0], queued: queued.slice(1) });
      this.add(chat, { id, role: "assistant", text: goesOn ? "Still at it." : this.one(["It is done.", "It is done. Shall I go on?"]), sentAt: idle.created, turn });
      this.told(`the agent ${goesOn ? "says how it is going" : "is done"} in ${chat}`);
    }
    const { following } = bench.state;
    if (following === "live" && this.chance(0.02)) {
      this.told("the chat is out of reach");
      bench.chat.give({ kind: "status", status: "reconnecting" });
    } else if (following === "live") this.tell();
    else if (this.calm || this.roll() < 0.6) {
      this.tell();
      bench.chat.give({ kind: "status", status: "live" });
      for (const { listen } of bench.chat.listeners.slice(1)) listen({ kind: "status", status: "live" });
    }
    await bench.settle();
  }

  // Slop Voice takes the call, and all that it was sent.
  private async slopVoice() {
    const { bench } = this;
    for (const stream of bench.transport.streams) {
      const ears = this.ears.get(stream) ?? new Ears(stream);
      this.ears.set(stream, ears);
      if (!ears.ready && !stream.signal.aborted && stream === bench.stream) {
        ears.ready = true;
        await stream.ready(bench.renewAfterMs); // oxlint-disable-line no-await-in-loop -- one after another
        await bench.settle(); // oxlint-disable-line no-await-in-loop -- as above
        if (bench.state.talk !== "off") bench.isHeard();
      }
      ears.catchUp(() => this.begun());
      await ears.confirm(); // oxlint-disable-line no-await-in-loop -- as above
    }
  }

  private async after() {
    const { bench } = this;
    await bench.settle();
    await this.slopVoice();
    await this.agent();
    await vi.advanceTimersByTimeAsync(LAG_MS);
    if (bench.state.hands && bench.state.talk !== "off") bench.isHeard();
    await this.slopVoice();
    const { shown } = bench;
    if (shown.slice(this.listed).includes("list")) {
      this.away = true;
      bench.desk.setAway(true);
    }
    this.listed = shown.length;
    const { state } = bench;
    // The page waits a second for more of a command.
    const saying = [...this.ears.values()].some(ears => ears.hearing ?? ears.saying.length);
    if (!saying && performance.now() - this.wroteAt > 1000) this.naming = false;
    this.settle(state.notice);
    const held = new Set([...state.held, ...state.unsent].flatMap(({ text }) => numbers(text)));
    for (const [number, work] of this.work) {
      work.shown ||= held.has(number);
      if (work.chat === state.chat?.id) work.moved = false;
      // Nobody is there to miss what would have been held in a chat they left.
      else if (work.stray && !work.shown) work.settled = true;
    }
    this.log.push(...this.record.take().map(line => `  ${line}`));
    this.checkState();
  }

  async begin() {
    this.bench.desk.enter(this.bench.page);
    this.bench.desk.select("7");
    await this.after();
  }

  async step() {
    const options = this.options();
    let at = this.roll() * options.reduce((sum, [weight]) => sum + weight, 0);
    const [, what, act] = options.find(([weight]) => (at -= weight) < 0) ?? options[0];
    this.told(what);
    await act();
    await this.after();
  }

  // end has all come right again, and sees that nothing was lost and that the
  // user can go on.
  async end() {
    const { bench } = this;
    const { desk } = bench;
    this.calm = true;
    this.told("all comes right");
    if (this.away) desk.setAway(this.away = false);
    desk.endHandsFree();
    desk.discard();
    await this.after();
    await pass(bench, 60_000);
    for (const id of ["7", ...bench.chat.recent.map(one => one.id), "7"]) {
      desk.select(id);
      await this.after(); // oxlint-disable-line no-await-in-loop -- one chat after another
      await this.after(); // oxlint-disable-line no-await-in-loop -- as above
      await this.answerAll(); // oxlint-disable-line no-await-in-loop -- as above
    }
    this.checkKept();
    desk.press();
    await bench.settle();
    bench.hear();
    desk.release();
    await this.after();
    const ears = this.current!;
    if (!ears.saying.length) throw wrong("there is no way on: the button does nothing");
    ears.saying.splice(0, ears.saying.length - 1);
    await this.write(ears, { text: "Check part 99999.", doubts: [] });
    await this.after();
    if (!bench.chat.sent.some(({ text }) => text === "Check part 99999.")) throw wrong("there is no way on: nothing is sent");
  }

  private async answerAll() {
    const { bench } = this;
    for (let i = 0; i < 100; i++) {
      const { command, question, doubtfulCancel, transcribing, sending, seeking } = bench.state;
      for (const ears of this.ears.values()) {
        while (ears.saying.length && !ears.stream.signal.aborted) await this.write(ears, { text: "", doubts: [] }); // oxlint-disable-line no-await-in-loop -- in turn
      }
      if (doubtfulCancel) bench.desk.keepTurn();
      if (command) {
        this.settle(command.text);
        bench.desk.dropCommand(command.key);
      } else if (question) {
        this.approve(question.text);
        bench.desk.answer(question.key, question.text);
      } else if (!transcribing && !sending && !seeking) return;
      await this.after(); // oxlint-disable-line no-await-in-loop -- in turn
    }
    throw wrong("there is no way on: it never stops asking");
  }
}
