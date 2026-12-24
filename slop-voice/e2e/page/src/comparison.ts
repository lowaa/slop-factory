import { pause } from "./measure.ts";

// How long each part of the test lasts. A browser test hurries.
const PART_MS = Number(new URLSearchParams(location.search).get("part") ?? 4000);
const SENTENCE = "“Please read me the second finding again.”";

const outcomes: Record<string, string> = {
  interrupted: "Your voice interrupted it.",
  early: "Somebody was already talking as it began, so it waited: repeat the test.",
  "": "Your voice did NOT interrupt it.",
};

type Ports = { tell: (text: string) => void; speak: () => string; stop: (playbackId: string) => void };

// Comparison has the user talk before, over and after a reply, to see whether
// the reply's sound changes how loud they are and whether they are heard.
export class Comparison {
  readonly #ports: Ports;
  #levels: number[] = [];
  #hearing = false;
  #cut = false;
  readonly #ends = new Map<string, string>();
  readonly #begun = new Set<string>();

  constructor(ports: Ports) {
    this.#ports = ports;
  }

  heard(levels: number[]) {
    this.#levels.push(...levels);
  }

  hearing(on: boolean) {
    this.#hearing = on;
  }

  ended(playbackId: string, reason: string) {
    this.#ends.set(playbackId, reason);
  }

  // sounded is told of each piece of speech that arrives to be played.
  sounded(playbackId: string) {
    this.#begun.add(playbackId);
  }

  // cut ends the test, as the session has.
  cut() {
    this.#cut = true;
  }

  async run() {
    this.#ports.tell("Get ready to talk…");
    await pause(PART_MS / 2);
    const before = await this.#part(`Say: ${SENTENCE}`);
    const alone = await this.#over("Stay quiet while it speaks.");
    const talked = await this.#over(`While it speaks, say: ${SENTENCE}`);
    const after = await this.#part(`Once more: ${SENTENCE}`);
    return `your voice was ${before} before, ${talked.level} over the reply and ${after} after. `
      + `The reply alone reached the microphone at ${alone.level} and ${alone.end === "interrupted" ? "WRONGLY interrupted itself" : "didn't interrupt itself"}. `
      + outcomes[talked.end ?? ""];
  }

  // part returns how loud the louder tenth of it was.
  async #part(tell: string, ms = PART_MS) {
    this.#ports.tell(tell);
    this.#levels = [];
    await pause(ms);
    if (this.#cut) throw new Error("the session ended");
    const sorted = this.#levels.filter(Number.isFinite).toSorted((a, b) => a - b);
    return sorted.length ? `${Math.round(sorted[Math.floor(sorted.length * 0.9)])} dB` : "silent";
  }

  async #over(tell: string) {
    // Speech waits for the user to finish.
    this.#ports.tell("Quiet for a moment…");
    for (let waited = 0; waited < 5 && (this.#hearing || waited === 0); waited++) await pause(PART_MS / 4); // oxlint-disable-line no-await-in-loop -- until it is quiet
    const playbackId = this.#ports.speak();
    // It takes a moment to be made, and waits for anyone who talks by then.
    while (!this.#cut && !this.#begun.has(playbackId)) await pause(50); // oxlint-disable-line no-await-in-loop -- until it is heard
    const early = this.#hearing;
    await pause(PART_MS / 8);
    const level = await this.#part(tell, PART_MS * 1.5);
    const end = early ? "early" : this.#ends.get(playbackId);
    this.#ports.stop(playbackId);
    return { level, end };
  }
}
