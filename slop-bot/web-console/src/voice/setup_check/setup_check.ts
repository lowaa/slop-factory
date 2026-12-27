import { MemoryStore } from "@slop-factory/storage";
import type { Sensitivity } from "@slop-factory/voice";
import type { DeskParts, DeskState, Desk } from "../desk";
import type { Overrides } from "../settings";
import { SettingsStore } from "../settings_store";
import { spokenOrder } from "../spoken_order";
import { Store } from "../store";
import { TURN_EVENT, type TurnTiming } from "../turn_times";
import { VoiceDesk } from "../voice_desk";
import { Ear, type Sound } from "./ear";
import type { Measures, Overheard, Talked } from "./findings";
import { garden, longReply, practice, PretendChat, shortReply } from "./pretend_chat";
import { score } from "./score";
import { steps } from "./steps";

// The user's own settings are in settings. The rest is what a desk needs, but
// for anything of Console's.
export type CheckParts = Pick<DeskParts, "transport" | "readiness" | "speaker" | "settings" | "now" | "openMicrophone">;

interface Line {
  key: number;
  text: string;
  became: "sent" | "asked" | "held";
}

export interface CheckState {
  // Past the last step, it is over.
  step: number;
  // What was heard in this step, until the next.
  lines: readonly Line[];
  tookMs?: number;
  // The reply of this step that was asked for last.
  sound?: Sound;
  // What the page asked or said aloud.
  announced?: string;
  // Of a step that waits. listening: until who is still talking has ended.
  wait: "no" | "counting" | "listening" | "over";
  left: number;
  stopped: boolean;
  // How often a reply went on to its end, though it was to be interrupted.
  misses: number;
  arrived: boolean;
  measures: Measures;
  // As it was during the check, once that is over.
  sensitivity: Sensitivity;
}

// A reply that hasn't begun by then most likely won't. One that does is still told of.
const SOUND_WITHIN_MS = 12_000;

const fresh = { lines: [], tookMs: undefined, sound: undefined, announced: undefined, wait: "no", left: 0, stopped: false, misses: 0, arrived: false } satisfies Partial<CheckState>;

// Its own, so that a reply is long enough to talk over, quiet hours silence
// nothing, and what sounds is what the check asks about.
const plainly: Overrides = { preset: "concise", verbosity: "normal", quietHours: "", signals: false };

const start: CheckState = { ...fresh, step: 0, measures: {}, sensitivity: "normal" };

const isBusy = ({ hands, transcribing, sending }: DeskState) => !!hands?.hearing || transcribing || sending;

// SetupCheck leads somebody through trying their microphone and speaker on a
// desk of its own, which talks to a pretend chat. It keeps nothing: what it
// measured is gone with the page, and what was heard with each step.
export class SetupCheck {
  readonly state = new Store(start);
  readonly desk: Desk;
  private readonly ear: Ear;
  private readonly chat = new PretendChat(text => this.wrote(text, "sent"));
  // Of the words heard in this step.
  private levels: { text: string; levelDb: number }[] = [];
  // What was held or asked about before is new only once.
  private keys = 0;
  private readonly known = new Set<string>();
  // A reply was talked over in this step.
  private cut = false;
  private timer?: ReturnType<typeof setInterval>;
  private silence?: ReturnType<typeof setTimeout>;
  private stops: (() => void)[] = [];

  // chat is the conversation whose settings are checked, if there is one.
  constructor(parts: CheckParts, chat?: string) {
    const settings = new SettingsStore(new MemoryStore());
    for (const id of [practice, garden]) settings.change(id, { ...(chat && parts.settings.of(chat)), ...plainly });
    settings.agree(parts.settings.consents());
    this.ear = new Ear(parts.transport, {
      wrote: (text, levelDb) => this.transcribed(text, levelDb),
      announced: announced => this.update({ announced }),
      sounded: sound => this.sounded(sound),
    });
    this.desk = new VoiceDesk({
      ...parts, transport: this.ear, settings, chat: this.chat, storage: new MemoryStore(), ticket: () => Promise.resolve("missing"), repositories: () => Promise.resolve([]),
    });
  }

  get step() {
    return steps.at(this.state.snapshot().step);
  }

  // start is for as long as the page is shown.
  start() {
    const timed = ({ detail }: CustomEvent<TurnTiming>) => { if (detail.overheadMs !== undefined) this.update({ tookMs: detail.overheadMs }); };
    globalThis.addEventListener(TURN_EVENT, timed);
    this.stops = [this.desk.state.subscribe(() => this.look()), () => globalThis.removeEventListener(TURN_EVENT, timed)];
    this.enter();
  }

  private enter() {
    this.desk.enter({ go: chat => this.desk.select(chat), showList: () => { /* the pretend chats are listed nowhere */ }, hideList: () => { /* nor is there a list to put away */ } });
    this.desk.select(practice);
  }

  stop() {
    for (const stop of this.stops.splice(0)) stop();
    this.desk.leave();
    this.clear();
    this.chat.forget();
    this.state.set(start);
  }

  // Each of these is for a tap, which lets the page sound and use the microphone.
  play() {
    const { misses, stopped } = this.state.snapshot();
    // It went quiet for something else than "stop".
    this.update({ sound: undefined, stopped: false, misses: misses + (this.cut && !stopped ? 1 : 0) });
    this.cut = false;
    if (this.step?.kind === "stop") this.desk.readAloud(longReply, { moreDetail: true });
    else this.desk.readAloud(shortReply);
  }

  begin() {
    const { seconds = 0 } = this.step ?? {};
    this.reset();
    this.update({ wait: "counting", left: seconds });
    this.timer = setInterval(() => {
      const left = this.state.snapshot().left - 1;
      if (left <= 0) clearInterval(this.timer);
      this.update({ left, wait: left > 0 ? "counting" : "listening" });
      this.look();
    }, 1000);
  }

  // next notes how the step went and goes on. listen: how the reply sounded.
  next(listen?: Measures["listen"]) {
    const { measures, step } = this.state.snapshot();
    this.goTo(step + 1, { ...measures, ...this.measured(listen) });
  }

  skip() {
    const { measures, step } = this.state.snapshot();
    this.goTo(step + 1, measures);
  }

  // finish leaves out all that is left.
  finish() {
    this.goTo(steps.length, this.state.snapshot().measures);
  }

  again() {
    this.state.set(start);
    this.enter();
  }

  private goTo(step: number, measures: Measures) {
    this.ear.dropUnwritten();
    this.reset();
    this.update({ step, measures });
    if (step < steps.length) return;
    this.update({ sensitivity: this.desk.state.snapshot().personal.settings.sensitivity });
    this.desk.leave();
    this.chat.forget();
  }

  // reset leaves nothing that a step said or asked to the next.
  private reset() {
    const { question, command, held } = this.desk.state.snapshot();
    this.desk.stopSpeaking();
    if (question) this.desk.forget(question.key);
    if (command) this.desk.dropCommand(command.key);
    const newest = held.at(-1);
    if (newest) this.desk.dropHeldWords(newest.key, true);
    this.clear();
    this.update(fresh);
  }

  private clear() {
    clearInterval(this.timer);
    clearTimeout(this.silence);
    this.levels = [];
    this.cut = false;
  }

  private update(change: Partial<CheckState>) {
    this.state.set({ ...this.state.snapshot(), ...change });
  }

  private transcribed(text: string, levelDb: number | undefined) {
    if (levelDb !== undefined) this.levels.push({ text, levelDb });
    if (this.cut && spokenOrder(text) === "quiet") this.update({ stopped: true });
  }

  private sounded(sound: Sound) {
    clearTimeout(this.silence);
    if (sound === "waiting") this.silence = setTimeout(() => this.update({ sound: "silent" }), SOUND_WITHIN_MS);
    if (sound === "cut") this.cut = true;
    const missed = sound === "over" && this.step?.kind === "stop" && this.state.snapshot().sound === "playing";
    this.update({ sound, misses: this.state.snapshot().misses + (missed ? 1 : 0) });
  }

  // wrote is once for the same words, which may be sent after a question.
  private wrote(text: string, became: Line["became"]) {
    const { lines } = this.state.snapshot();
    this.update({ lines: [...lines.filter(line => line.text !== text || line.became !== "asked"), { key: ++this.keys, text, became }] });
  }

  private look() {
    const now = this.desk.state.snapshot();
    for (const { key, text } of [...now.held, ...now.unsent]) if (this.isNew(`held ${key}`)) this.wrote(text, "held");
    if (now.question && this.isNew(`asked ${now.question.key}`)) this.wrote(now.question.text, "asked");
    const { wait, arrived } = this.state.snapshot();
    if (this.step?.kind === "switch" && now.chat?.id === garden && !arrived) this.update({ arrived: true });
    if (wait === "listening" && !isBusy(now)) this.update({ wait: "over" });
  }

  private isNew(key: string) {
    const known = this.known.has(key);
    this.known.add(key);
    return !known;
  }

  private measured(listen: Measures["listen"]): Measures {
    const { step } = this;
    const { stopped, misses, arrived, sound } = this.state.snapshot();
    switch (step?.kind) {
      case "listen": return { listen };
      case "talk": return { [step.name]: this.talked(step.say!) };
      case "wait": return { [step.name]: this.overheard() };
      // A reply that never sounded says nothing of the user's "stop".
      case "stop": return sound === "silent" ? { listen: "silent" } : { stop: { worked: stopped, misses } };
      case "switch": return { switch: arrived };
      default: return {};
    }
  }

  private talked(say: string): Talked {
    const { lines, tookMs, sound } = this.state.snapshot();
    const became = (["sent", "asked", "held"] as const).find(one => lines.some(line => line.became === one)) ?? "nothing";
    // A cough beside the sentence is quieter than it.
    const levelDb = this.levels.length ? Math.max(...this.levels.map(one => one.levelDb)) : undefined;
    return { became, levelDb, tookMs, silent: sound === "silent", score: lines.length ? score([say], lines.map(({ text }) => text).join(" "), true) : undefined };
  }

  private overheard(): Overheard {
    const { lines } = this.state.snapshot();
    const sent = lines.filter(({ became }) => became !== "held");
    return {
      sent: sent.length, held: lines.length - sent.length,
      levels: this.levels.filter(({ text }) => sent.some(line => line.text.includes(text))).map(({ levelDb }) => levelDb),
    };
  }
}
