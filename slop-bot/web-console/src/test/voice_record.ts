import { closed, type DeskState } from "../voice/desk";
import type { VoiceBench } from "./voice";

const quoted = (texts: readonly { text: string }[]) => texts.map(({ text }) => `“${text}”`).join(", ");

function asked({ command, question, doubtfulCancel }: DeskState) {
  return {
    command: command && `${command.ask.kind} “${command.text}”${command.aloud ? "" : ", on screen"}`,
    question: question && `${question.why} “${question.text}”${question.aloud ? "" : ", on screen"}`,
    "to cancel": doubtfulCancel?.why,
  };
}

// brief is all of the state that a user could tell from the page, each part in
// words. What is left out is what goes with the chat itself, such as its
// messages, and how it is heard and spoken.
function brief(state: DeskState): Record<string, string | undefined> {
  const { chat, problem, hands, talk, voice, held, unsent, draft, unspoken, notice, announcement } = state;
  const flags = ["cutOff", "recovered", "unsure", "transcribing", "sending", "cancelling", "seeking", "speaking", "reading"] as const;
  return {
    chat: problem ?? chat?.id ?? "opening",
    "connection to it": chat && state.following,
    "closed to talk": closed(state),
    "hands-free": hands && (hands.muted ? "muted" : hands.hearing ? "hearing" : "on"),
    microphone: talk, voice, ...asked(state),
    held: held.length ? quoted(held) : undefined,
    "not sent": unsent.length ? quoted(unsent) : undefined,
    typed: draft === undefined ? undefined : `“${draft}”`,
    "not read out": unspoken.length ? unspoken.join() : undefined,
    notice, "page says": announcement,
    ...Object.fromEntries(flags.map(flag => [flag, state[flag] ? "yes" : undefined])),
  };
}

// VoiceRecord writes down all that comes out of the desk since it was last
// asked: what it shows, says, sends, asks of the daemon and tells Slop Voice.
export class VoiceRecord {
  private readonly bench: VoiceBench;
  private shown: Record<string, string | undefined>;
  private readonly seen = new Map<string, number>();

  constructor(bench: VoiceBench) {
    this.bench = bench;
    this.shown = brief(bench.state);
    this.take();
  }

  take(): string[] {
    const { chat, transport, speakers, shown } = this.bench;
    const lines = [
      ...this.fresh("prompts", chat.sent).map(({ action, text, chat: to }) => `sends to ${to} (${action}): “${text}”`),
      ...this.fresh("cancels", chat.cancelled).map(({ chat: of, turn }) => `cancels turn ${turn} of ${of}`),
      ...this.fresh("chats", chat.created).map(({ title }) => `makes a chat: “${title}”`),
      ...this.fresh("names", chat.renamed).map(({ chat: of, title }) => `renames ${of}: “${title}”`),
      ...this.fresh("places", shown).map(place => `goes to ${place}`),
      ...transport.streams.flatMap((stream, i) => this.toSlopVoice(`stream ${i}`, stream)),
      ...speakers.flatMap(({ log }, i) => this.fresh(`speaker ${i}`, log)).filter(line => line.startsWith("play lost")).map(() => "sounds that nobody listens"),
    ];
    return [...lines, ...this.changes()];
  }

  private fresh<T>(what: string, all: readonly T[]): T[] {
    const from = this.seen.get(what) ?? 0;
    this.seen.set(what, all.length);
    return all.slice(from);
  }

  private toSlopVoice(name: string, { sent, mode, reason, signal }: VoiceBench["stream"]) {
    const lines = this.seen.has(name) ? [] : [`connects (${mode}, ${reason})`];
    for (const message of this.fresh(name, sent)) {
      if (message.kind === "speak") lines.push(`says${message.source === "announcement" ? "" : ` (${message.source})`}: “${message.text}”`);
      else if (message.kind === "stop_playback") lines.push("stops what is said");
      else if (message.kind === "discard_input") lines.push("drops what is heard");
      else if (message.kind === "end_of_input") lines.push("ends what is heard");
    }
    if (signal.aborted && !this.seen.has(`${name} over`)) {
      this.seen.set(`${name} over`, 1);
      lines.push("hangs up");
    }
    return lines;
  }

  private changes() {
    const now = brief(this.bench.state);
    const before = this.shown;
    this.shown = now;
    return Object.keys({ ...before, ...now }).filter(key => before[key] !== now[key]).map(key => `${key}: ${now[key] ?? "none"}`);
  }
}
