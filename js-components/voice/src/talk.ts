import { LevelMeter } from "./level.ts";
import { Microphone, MicrophoneError, type MicrophoneOptions, type MicrophoneProblem } from "./microphone.ts";
import { INPUT_RATE } from "./pcm.ts";
import type { VoiceSession } from "./session.ts";

// opening: nothing is recorded yet. listening: what is said now is
// being recorded and sent to Slop Voice. paused: the microphone is on, and
// what it hears goes nowhere.
export type TalkState = "off" | "opening" | "listening" | "paused";

export type TalkOptions = {
  onState: (state: TalkState) => void;
  // How loud it is, from 0 to 1, while listening.
  onLevel?: (level: number) => void;
  // The microphone couldn't be opened, or was taken away. What was being said
  // is discarded.
  onProblem: (problem: MicrophoneProblem) => void;
  openMicrophone?: (options: MicrophoneOptions) => Promise<OpenMicrophone>;
};

export type OpenMicrophone = Pick<Microphone, "finish" | "release">;

// skip is how many samples are still to be dropped, and rest what comes after
// the button was let go.
type Hold = { session?: VoiceSession; mic?: OpenMicrophone; paused: boolean; skip: number; rest?: Int16Array[] };

// A microphone gives what it heard a little late, so that what comes first
// after a pause may be the end of what was played during it.
const LATE_SAMPLES = INPUT_RATE / 5;

// Talk has the microphone for as long as the page holds it open: while a
// button is held, or for a hands-free conversation until it is muted. What
// opens it, and what else ends a hold, are the page's.
export class Talk {
  readonly #options: TalkOptions;
  readonly #meter: LevelMeter;
  #state: TalkState = "off";
  #hold: Hold | undefined;

  constructor(options: TalkOptions) {
    this.#options = options;
    this.#meter = new LevelMeter(level => options.onLevel?.(level));
  }

  get state() {
    return this.#state;
  }

  // open asks for the microphone, so call it from the handler of a press.
  // session may still be opening: nothing said before then is recorded.
  open(session: Promise<VoiceSession>) {
    if (this.#hold) return;
    const hold: Hold = { paused: false, skip: 0 };
    this.#hold = hold;
    this.#become("opening");
    void this.#openMicrophone(hold);
    session.then(
      opened => { hold.session = opened; },
      // Whoever opened the session says why.
      () => { if (this.#hold === hold) this.discard(); },
    );
  }

  // finish ends the utterance and returns its number, or undefined when
  // nothing was recorded, or if the server decides where utterances end.
  finish(): number | undefined {
    const hold = this.#hold;
    if (!hold?.mic || this.#state !== "listening") return this.#letGo()?.session?.endInput();
    // The end of what was said may still be on its way here.
    const rest: Int16Array[] = [];
    hold.rest = rest;
    const last = hold.mic.finish().then(() => rest);
    this.#leave();
    return hold.session?.endInput(last);
  }

  // discard drops what was being said.
  discard() {
    const hold = this.#letGo();
    hold?.session?.discardInput();
  }

  // pause drops what was being said, and what is heard from now on, but keeps
  // the microphone: a phone may switch its sound over as one is let go, and
  // lose the start of what is played next.
  pause() {
    const hold = this.#hold;
    if (!hold || hold.paused) return;
    hold.paused = true;
    hold.session?.discardInput();
    this.#meter.reset();
    this.#become("paused");
  }

  // resume listens again after a pause.
  resume() {
    const hold = this.#hold;
    if (!hold?.paused) return;
    hold.paused = false;
    hold.skip = LATE_SAMPLES;
    if (!hold.mic) this.#become("opening");
  }

  async #openMicrophone(hold: Hold) {
    const open = this.#options.openMicrophone ?? (options => Microphone.open(options));
    try {
      const mic = await open({ onAudio: samples => this.#heard(hold, samples), onLost: () => this.#failed(hold, "busy") });
      // Let go meanwhile, perhaps to answer the browser's question.
      if (this.#hold === hold) hold.mic = mic;
      else mic.release();
    } catch (err) {
      this.#failed(hold, err instanceof MicrophoneError ? err.problem : "busy");
    }
  }

  #heard(hold: Hold, samples: Int16Array) {
    hold.rest?.push(samples);
    if (this.#hold !== hold || hold.paused || !hold.session || !samples.length) return;
    if (hold.skip > 0) {
      hold.skip -= samples.length;
      return;
    }
    this.#become("listening");
    hold.session.sendAudio(samples);
    this.#meter.add(samples);
  }

  #failed(hold: Hold, problem: MicrophoneProblem) {
    if (this.#hold !== hold) return;
    this.discard();
    this.#options.onProblem(problem);
  }

  #letGo() {
    const hold = this.#hold;
    this.#hold = undefined;
    hold?.mic?.release();
    this.#leave();
    return hold;
  }

  #leave() {
    this.#hold = undefined;
    this.#meter.reset();
    this.#become("off");
  }

  #become(state: TalkState) {
    if (state === this.#state) return;
    this.#state = state;
    this.#options.onState(state);
  }
}
