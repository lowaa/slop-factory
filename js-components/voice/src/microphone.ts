import { INPUT_RATE } from "./pcm.ts";
import { Resampler } from "./resampler.ts";

export type MicrophoneProblem = "insecure" | "unsupported" | "denied" | "missing" | "busy";

// What to tell the user, with what they can do about it.
export const microphoneHelp: Record<MicrophoneProblem, string> = {
  insecure: "Your browser allows the microphone only on a secure page, and this one was opened over plain http. "
    + "Open Console at its Tailscale address instead, the one that starts with https:// and ends in .ts.net.",
  unsupported: "This browser can't record from a microphone here. Try an up-to-date Chrome, Safari or Firefox.",
  denied: "The microphone is blocked for this page. Allow it in your browser's settings for this site, then try again.",
  missing: "No microphone was found. Connect one, then try again.",
  busy: "The microphone couldn't be started. Another app may be using it.",
};

export class MicrophoneError extends Error {
  readonly problem: MicrophoneProblem;

  constructor(problem: MicrophoneProblem) {
    super(microphoneHelp[problem]);
    this.name = "MicrophoneError";
    this.problem = problem;
  }
}

// microphoneProblem is why this page can't have a microphone at all, which
// a page can say before anyone tries.
export function microphoneProblem(): "insecure" | "unsupported" | undefined {
  if (!globalThis.isSecureContext) return "insecure";
  if (!navigator.mediaDevices?.getUserMedia || typeof AudioWorkletNode === "undefined") return "unsupported";
  return undefined;
}

function problemOf(err: unknown): MicrophoneProblem {
  switch (err instanceof DOMException ? err.name : "") {
    case "NotAllowedError":
    case "SecurityError":
      return "denied";
    case "NotFoundError":
    case "OverconstrainedError":
      return "missing";
    default:
      return "busy";
  }
}

// How long to wait for the last of the audio. It takes a few milliseconds,
// unless the system has stopped the audio thread: then it never comes.
const LAST_AUDIO_MS = 500;

export type MicrophoneOptions = {
  // Given 16 kHz audio as it is captured, whether or not a stream is open.
  onAudio: (samples: Int16Array) => void;
  // The browser or the system took the microphone away.
  onLost?: () => void;
  // Evens out how loud the user is. Off unless asked for: a desktop browser
  // does it by moving the system's own input level, turns it down as a reply
  // is played, when the user must be heard over it, and leaves it there.
  autoGainControl?: boolean;
};

// Microphone is held from open to release, whatever else comes and goes.
export class Microphone {
  readonly #options: MicrophoneOptions;
  readonly #stream: MediaStream;
  readonly #context: AudioContext;
  #capture: MessagePort | undefined;
  // Called once there is no more to come from the audio thread.
  #emptied = () => {};

  // Call it from the handler of a tap.
  static async open(options: MicrophoneOptions): Promise<Microphone> {
    const problem = microphoneProblem();
    if (problem) throw new MicrophoneError(problem);
    let stream: MediaStream;
    try {
      stream = await navigator.mediaDevices.getUserMedia({
        audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true, autoGainControl: options.autoGainControl ?? false },
      });
    } catch (err) {
      throw new MicrophoneError(problemOf(err));
    }
    const mic = new Microphone(options, stream);
    try {
      await mic.#start();
    } catch {
      mic.release();
      throw new MicrophoneError("busy");
    }
    return mic;
  }

  private constructor(options: MicrophoneOptions, stream: MediaStream) {
    this.#options = options;
    this.#stream = stream;
    // At the microphone's own rate: Firefox can't connect the two otherwise.
    this.#context = new AudioContext();
  }

  async #start() {
    // Never inlined: a data: URL falls foul of Console's security policy.
    await this.#context.audioWorklet.addModule(new URL("./capture_worklet.js?no-inline", import.meta.url));
    const capture = new AudioWorkletNode(this.#context, "slop-voice-capture", { numberOfOutputs: 0 });
    const resampler = new Resampler(this.#context.sampleRate, INPUT_RATE);
    capture.port.addEventListener("message", ({ data }: MessageEvent<Float32Array | null>) => {
      if (!data) this.#emptied();
      else if (this.#stream.active) this.#options.onAudio(resampler.push(data));
    });
    capture.port.start();
    this.#capture = capture.port;
    this.#context.createMediaStreamSource(this.#stream).connect(capture);
    this.#stream.getAudioTracks()[0].addEventListener("ended", () => {
      this.release();
      this.#options.onLost?.();
    });
    await this.#context.resume();
  }

  // What the browser really applied: it may ignore what was asked for.
  get processing() {
    const { echoCancellation, noiseSuppression, autoGainControl } = this.#stream.getAudioTracks()[0].getSettings();
    return { echoCancellation: Boolean(echoCancellation), noiseSuppression: Boolean(noiseSuppression), autoGainControl: Boolean(autoGainControl) };
  }

  // finish releases it once onAudio has had all that was heard until now, some
  // of which is still on its way from the audio thread. It never rejects.
  async finish() {
    if (this.#stream.active) {
      await new Promise<void>(resolve => {
        const late = setTimeout(resolve, LAST_AUDIO_MS);
        this.#emptied = () => {
          clearTimeout(late);
          resolve();
        };
        this.#capture?.postMessage("empty");
      });
    }
    this.release();
  }

  release() {
    this.#emptied();
    for (const track of this.#stream.getTracks()) track.stop();
    if (this.#context.state !== "closed") void this.#context.close();
  }
}
