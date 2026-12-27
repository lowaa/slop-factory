import type { TestStream } from "@slop-factory/voice/testing";
import type { TestSpeaker, VoiceBench } from "./voice";

type Told = TestStream["sent"][number];

// follow has every item that is added to a list go to hear as well, at once.
function follow<T>(all: T[], hear: (item: T) => void) {
  const push = all.push.bind(all);
  all.push = (...items) => {
    items.forEach(hear);
    return push(...items);
  };
}

const toSlopVoice: Partial<Record<Told["kind"], string>> = {
  stop_playback: "stops what is said", discard_input: "drops what is heard", end_of_input: "ends what is heard",
  set_sensitivity: "sets how easily it is interrupted", set_listening: "says what to listen for", turn_report: "reports a turn",
};

function describe(told: Told) {
  return told.kind === "speak" ? `says (${told.source})` : toSlopVoice[told.kind];
}

// VoiceOrder writes down what comes out of the desk in the order that it does,
// through whichever way out: to the agent, to Slop Voice, to the speaker, and the
// microphone and the page. VoiceRecord takes each of those by itself.
export class VoiceOrder {
  private lines: string[] = [];

  constructor(bench: VoiceBench) {
    const { chat, transport, speakers, shown } = bench;
    const says = (line: string | undefined) => { if (line) this.lines.push(line); };
    follow(chat.sent, ({ action }) => says(`sends to the agent (${action})`));
    follow(chat.cancelled, () => says("cancels the turn"));
    follow(chat.created, () => says("makes a chat"));
    follow(chat.renamed, () => says("renames a chat"));
    follow(chat.opened, () => says("opens the chat"));
    follow(shown, place => says(place === "list" ? "shows the list" : "goes to a chat"));
    follow(transport.streams, stream => {
      says(`calls (${stream.mode}, ${stream.reason})`);
      stream.signal.addEventListener("abort", () => says("hangs up"));
      follow(stream.sent, told => says(describe(told)));
    });
    follow(speakers, speaker => this.speaker(speaker, says));
    this.microphone(bench, says);
  }

  // take gives what came since it was last asked. The same twice is once.
  take() {
    const { lines } = this;
    this.lines = [];
    return lines.filter((line, at) => line !== lines[at - 1]);
  }

  private speaker({ log }: TestSpeaker, says: (line: string) => void) {
    follow(log, line => {
      if (line === "unlock" || line === "close") says(`${line}s the speaker`);
      else if (line === "cue") says("sounds that it was heard");
      else if (line.startsWith("play lost")) says("sounds that nobody listens");
    });
  }

  private microphone(bench: VoiceBench, says: (line: string) => void) {
    let { microphones } = bench;
    Object.defineProperty(bench, "microphones", {
      get: () => microphones,
      set: (now: number) => {
        says(now > microphones ? "opens the microphone" : "lets go of the microphone");
        microphones = now;
      },
    });
  }
}
