import type { TurnReport } from "@slop-factory/voice";

// Spoken is what is known of a prompt's words once they are written down.
export interface Spoken {
  input: TurnReport["input"];
  // When their last sound was, by performance.now(), as are the other times.
  at?: number;
}

export interface Submitted {
  spoken: Spoken;
  at: number;
  // The user was asked something first.
  waited: boolean;
}

// What a page's own measurements can use of a turn. It has no words, and
// nothing that tells which turn it was.
export interface TurnTiming extends TurnReport {
  // What voice took of the turn, which leaves out the agent. Only of a turn
  // that nothing but voice and the agent held up.
  overheadMs?: number;
  // How much of it the browser says is the sound device's.
  outputLatencyMs?: number;
}

export const TURN_EVENT = "slop-voice-turn";

declare global {
  interface WindowEventMap {
    [TURN_EVENT]: CustomEvent<TurnTiming>;
  }
}

interface Open extends Submitted {
  repliedAt?: number;
}

// While voice is away there are few turns to tell of.
const MAX_UNTOLD = 20;

const between = (from: number | undefined, to: number | undefined) =>
  from === undefined || to === undefined ? undefined : Math.max(0, to - from);

// TurnTimes follows spoken prompts from their last sound to the reply's
// first, by the turn each began.
export class TurnTimes {
  // Reports whether it could be sent.
  private readonly report: (report: TurnReport) => boolean;
  private readonly open = new Map<string, Open>();
  private untold: TurnReport[] = [];

  constructor(report: (report: TurnReport) => boolean) {
    this.report = report;
  }

  submitted(turn: string, prompt: Submitted) {
    this.open.set(turn, { ...prompt });
  }

  replied(turn: string | undefined) {
    const open = turn && this.open.get(turn);
    if (open) open.repliedAt = performance.now();
  }

  // audible: the user began to hear the reply. waited is what it had to wait for.
  audible(turn: string | undefined, at: number, waited: "user" | "speech" | undefined, outputLatencyMs: number) {
    const open = turn && this.open.get(turn);
    if (!open) return;
    const outcome = open.waited || waited === "user" ? "awaited_user" : waited ? "awaited_speech" : "spoken";
    this.over(turn, { outcome, replyToAudioMs: between(open.repliedAt, at) }, outputLatencyMs);
  }

  // joined: another prompt's reply answers it too, and is timed for both.
  joined(turn: string) {
    this.open.delete(turn);
  }

  // silent: the reply won't be heard, unless it already was.
  silent(turn: string | undefined) {
    if (turn && this.open.has(turn)) this.over(turn, { outcome: "not_spoken" });
  }

  // forget is for when no reply is waited for any more.
  forget() {
    for (const turn of this.open.keys()) this.silent(turn);
  }

  // flush sends what couldn't be sent before.
  flush() {
    while (this.untold.length && this.report(this.untold[0])) this.untold.shift();
  }

  private over(turn: string, end: Pick<TurnReport, "outcome" | "replyToAudioMs">, outputLatencyMs?: number) {
    const { spoken, at, repliedAt } = this.open.get(turn)!;
    this.open.delete(turn);
    const report: TurnReport = { input: spoken.input, speechToPromptMs: between(spoken.at, at), agentWaitMs: between(at, repliedAt), ...end };
    const { outcome, speechToPromptMs, replyToAudioMs } = report;
    const whole = outcome === "spoken" && speechToPromptMs !== undefined && replyToAudioMs !== undefined;
    const detail: TurnTiming = { ...report, overheadMs: whole ? speechToPromptMs + replyToAudioMs : undefined, outputLatencyMs };
    globalThis.dispatchEvent(new CustomEvent(TURN_EVENT, { detail }));
    this.untold = [...this.untold, report].slice(-MAX_UNTOLD);
    this.flush();
  }
}
