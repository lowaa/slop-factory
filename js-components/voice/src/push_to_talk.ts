import { LevelMeter } from "./level.ts";
import { Microphone, MicrophoneError, type MicrophoneOptions, type MicrophoneProblem } from "./microphone.ts";
import type { VoiceSession } from "./session.ts";

// opening: held, and nothing is recorded yet. listening: what is said now is
// being recorded and sent to Slop Voice.
export type TalkState = "off" | "opening" | "listening";

export type PushToTalkOptions = {
  onState: (state: TalkState) => void;
  // How loud it is, from 0 to 1, while listening.
  onLevel?: (level: number) => void;
  // The microphone couldn't be opened, or was taken away. What was being said
  // is discarded.
  onProblem: (problem: MicrophoneProblem) => void;
  openMicrophone?: (options: MicrophoneOptions) => Promise<Pick<Microphone, "release">>;
};

type Hold = { session?: VoiceSession; mic?: Pick<Microphone, "release"> };

// PushToTalk has the microphone only while its button is held. The button
// itself, and what else ends a hold, are the page's.
export class PushToTalk {
  readonly #options: PushToTalkOptions;
  readonly #meter: LevelMeter;
  #state: TalkState = "off";
  #hold: Hold | undefined;

  constructor(options: PushToTalkOptions) {
    this.#options = options;
    this.#meter = new LevelMeter(level => options.onLevel?.(level));
  }

  get state() {
    return this.#state;
  }

  // press opens the microphone, so call it from the handler of the press.
  // session may still be opening: nothing said before then is recorded.
  press(session: Promise<VoiceSession>) {
    if (this.#hold) return;
    const hold: Hold = {};
    this.#hold = hold;
    this.#become("opening");
    void this.#openMicrophone(hold);
    session.then(
      opened => { hold.session = opened; },
      // Whoever opened the session says why.
      () => { if (this.#hold === hold) this.discard(); },
    );
  }

  // release ends the utterance and returns its number, or undefined when it
  // came before anything was recorded.
  release(): number | undefined {
    const hold = this.#letGo();
    return hold?.session?.endInput();
  }

  // discard drops what was being said.
  discard() {
    const hold = this.#letGo();
    hold?.session?.discardInput();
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
    if (this.#hold !== hold || !hold.session || !samples.length) return;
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
    this.#meter.reset();
    this.#become("off");
    return hold;
  }

  #become(state: TalkState) {
    if (state === this.#state) return;
    this.#state = state;
    this.#options.onState(state);
  }
}
