import {
  ConnectVoiceTransport,
  Microphone,
  MicrophoneError,
  type Mode,
  microphoneHelp,
  microphoneProblem,
  type Readiness,
  type Sensitivity,
  type SessionEnd,
  type TurnReport,
  VoiceSession,
  WebAudioPlayer,
} from "@slop-factory/voice";
import { Comparison } from "./comparison.ts";
import { levels, loudest, timeToSilence } from "./measure.ts";
import "./index.scss";

function element<T extends HTMLElement>(id: string, kind: new () => T): T {
  const found = document.getElementById(id);
  if (!(found instanceof kind)) throw new Error(`the page has no ${id}`);
  return found;
}

const connect = element("connect", HTMLButtonElement);
const disconnect = element("disconnect", HTMLButtonElement);
const talk = element("talk", HTMLButtonElement);
const drop = element("drop", HTMLButtonElement);
const mode = element("mode", HTMLSelectElement);
const sensitivity = element("sensitivity", HTMLSelectElement);
const measure = element("measure", HTMLButtonElement);
const gain = element("gain", HTMLSelectElement);
const compare = element("compare", HTMLButtonElement);
const SECOND = 16_000; // samples
const modes: Record<string, Mode> = { hands_free: "hands_free", dictation: "dictation" };
const sensitivities: Record<string, Sensitivity> = { off: "off", low: "low", normal: "normal", high: "high" };
const say = element("say", HTMLButtonElement);
const stop = element("stop", HTMLButtonElement);
const status = element("status", HTMLElement);
const reply = element("reply", HTMLTextAreaElement);

function report(event: string) {
  const item = document.createElement("li");
  item.textContent = `${new Date().toLocaleTimeString()} ${event}`;
  element("events", HTMLElement).prepend(item);
}

const unavailable: Record<Exclude<Readiness["status"], "ready">, string> = {
  not_ready: "Voice isn't ready yet.",
  refused: "Slop Voice refused this page. Sign in again, or check its secret and that this page's address is in allowed_origins.",
  unreachable: "Slop Voice can't be reached. Check that it is running, and that this page's address is in allowed_origins.",
};

const endings: Record<SessionEnd["reason"], string> = {
  closed: "Not connected",
  lost: "The connection was lost.",
  refused: "Slop Voice refused this page.",
  failed: "Voice stopped working.",
};

// ObservedPlayer tells of what it is given to play.
class ObservedPlayer extends WebAudioPlayer {
  onPlay: (playbackId: string) => void = () => {};

  override play(playbackId: string, pcm: Uint8Array) {
    super.play(playbackId, pcm);
    this.onPlay(playbackId);
  }
}

class TestPage {
  // ?voice= is Slop Voice's address, when it isn't the page's own.
  readonly #transport = new ConnectVoiceTransport(new URLSearchParams(location.search).get("voice") ?? location.origin);
  #player: ObservedPlayer | undefined;
  #session: VoiceSession | undefined;
  #microphone: Microphone | undefined;
  #talking = false;
  // How much audio has arrived since talking began.
  #heard = 0;
  #lost = false;
  // The loudest the microphone has heard since speech began to be played.
  #echo = -Infinity;
  readonly #speaking = new Set<string>();
  // While the guided test runs, what it wants to know of the session.
  #comparison: Comparison | undefined;

  async connect() {
    connect.disabled = true;
    status.textContent = "Connecting";
    this.#player ??= new ObservedPlayer();
    this.#player.onPlay = id => this.#comparison?.sounded(id);
    await this.#player.unlock();
    const readiness = await this.#transport.readiness();
    if (readiness.status !== "ready") {
      this.#idle(unavailable[readiness.status]);
      return;
    }
    const session = new VoiceSession({
      transport: this.#transport,
      mode: modes[mode.value] ?? "push_to_talk",
      player: this.#player,
      onTranscript: t => {
        report(`Transcript ${t.utterance}: ${t.text}`);
        if (t.speechMs !== undefined && t.levelDb !== undefined) report(`It had ${t.speechMs} ms of speech at ${Math.round(t.levelDb)} dB`);
        for (const { words, reason } of t.doubts) report(`Ask about "${words}": ${reason}`);
      },
      onSpeechStarted: e => {
        report(`Speaking ${e.utterance}`);
        this.#comparison?.hearing(true);
      },
      onTurnEnded: e => {
        report(`Turn ${e.utterance} ended`);
        this.#comparison?.hearing(false);
      },
      onInputDiscarded: e => report(`Discarded ${e.utterance}`),
      onInputFailed: f => report(`Utterance ${f.utterance} failed: ${f.reason}`),
      onSpeechPrepared: e => report(`About to say: ${e.speechClass}`),
      onPlaybackEnded: e => {
        this.#comparison?.ended(e.playbackId, e.reason);
        this.#playbackEnded(e.playbackId, e.reason === "interrupted" ? `interrupted, silent in ${Math.round(e.silentInMs)} ms`
          : [e.reason, e.failure].filter(Boolean).join(": "));
      },
      onRenewed: () => report("Moved to a new stream"),
      onEnded: end => this.#ended(end),
    });
    session.setSensitivity(sensitivities[sensitivity.value]);
    try {
      await session.start(this.#lost ? "recovery" : "first");
    } catch {
      this.#idle(endings.lost);
      return;
    }
    this.#session = session;
    this.#lost = false;
    status.textContent = "Connected";
    disconnect.disabled = say.disabled = false;
    compare.disabled = session === undefined || mode.value !== "hands_free" || microphoneProblem() !== undefined;
    mode.disabled = true;
    talk.disabled = microphoneProblem() !== undefined;
  }

  setSensitivity() {
    this.#session?.setSensitivity(sensitivities[sensitivity.value]);
  }

  async measure() {
    measure.disabled = true;
    try {
      const { heard, reported } = await timeToSilence();
      report(heard === undefined ? "The microphone didn't hear the tone. Turn the volume up." : `Silent ${heard} ms after it was stopped, and the browser says ${reported} ms`);
    } catch {
      report("Couldn't measure: the microphone or the sound isn't available");
    } finally {
      measure.disabled = false;
    }
  }

  disconnect() {
    this.#session?.close();
  }

  // guide runs the same test with the input level set by the browser, and then
  // left alone.
  async guide() {
    const session = this.#session;
    if (!session) return;
    compare.disabled = talk.disabled = say.disabled = gain.disabled = true;
    const was = gain.value;
    scrollTo(0, 0); // where it says what to do
    try {
      for (const setting of ["auto", "fixed"]) {
        const comparison = new Comparison({
          tell: text => this.#note(text), speak: () => session.speak(reply.value), stop: id => session.stopPlayback(id),
        });
        gain.value = setting;
        this.#stopTalking();
        this.#releaseMicrophone();
        await this.#startTalking(); // oxlint-disable-line no-await-in-loop -- one after the other
        if (!this.#talking) return;
        this.#comparison = comparison;
        report(`Input level ${setting === "auto" ? "set by the browser" : "left alone"}: ${await comparison.run()}`); // oxlint-disable-line no-await-in-loop -- as above
      }
      this.#note("Done. Thank you. Copy the list below.");
    } catch {
      this.#note("The test was cut short. Connect again to repeat it.");
    } finally {
      this.#comparison = undefined;
      gain.value = was;
      this.#stopTalking();
      this.#releaseMicrophone();
      gain.disabled = false;
      compare.disabled = talk.disabled = say.disabled = this.#session === undefined;
    }
  }

  // The microphone is opened again with the new setting.
  changeGain() {
    this.#stopTalking();
    this.#releaseMicrophone();
  }

  #stopTalking() {
    if (!this.#talking) return;
    this.#setTalking(false);
    this.#session?.endInput();
  }

  async toggleTalk() {
    if (this.#talking) this.#stopTalking();
    else await this.#startTalking();
  }

  async #startTalking() {
    try {
      this.#microphone ??= await Microphone.open({
        autoGainControl: gain.value === "auto",
        onAudio: samples => this.#hear(samples),
        onLost: () => {
          this.#microphone = undefined;
          this.#setTalking(false);
          this.#session?.endInput();
          report("The microphone was taken away");
        },
      });
    } catch (err) {
      if (!(err instanceof MicrophoneError)) throw err;
      this.#note(err.message);
      return;
    }
    if (!this.#session) { // it ended while the browser was asking
      this.#releaseMicrophone();
      return;
    }
    this.#note("");
    this.#setTalking(true);
  }

  discard() {
    this.#setTalking(false);
    this.#session?.discardInput();
  }

  #hear(samples: Int16Array) {
    if (!this.#talking || !this.#session) return;
    this.#session.sendAudio(samples);
    this.#comparison?.heard(levels(samples));
    if (this.#speaking.size) this.#echo = Math.max(this.#echo, loudest(samples));
    const before = this.#heard;
    this.#heard += samples.length;
    if (before < SECOND && this.#heard >= SECOND) report("A second of sound");
    if (before || !this.#microphone) return;
    const applied = Object.entries(this.#microphone.processing).filter(([, on]) => on).map(([name]) => name);
    report(`Listening, with ${applied.join(", ") || "no processing"}`);
  }

  speak() {
    if (!this.#session) return;
    this.#note(this.#talking ? "" : "The microphone is off, so talking over this can't work. Tap Talk first, then Speak.");
    this.#speaking.add(this.#session.speak(reply.value));
    stop.disabled = false;
  }

  // There is no agent here to wait for, so a test says how a turn went.
  reportTurn(turn: TurnReport) {
    return this.#session?.reportTurn(turn);
  }

  stopSpeaking() {
    for (const id of this.#speaking) this.#session?.stopPlayback(id);
  }

  showMicrophoneProblem() {
    const problem = microphoneProblem();
    if (problem) this.#note(microphoneHelp[problem]);
  }

  #note(text: string) {
    const note = element("microphone-note", HTMLElement);
    note.textContent = text;
    note.hidden = !text;
  }

  #setTalking(on: boolean) {
    this.#talking = on;
    this.#heard = 0;
    drop.disabled = !on;
    const listening = element("listening", HTMLElement);
    listening.dataset.on = String(on);
    listening.textContent = on ? "The microphone is ON. It is listening to you." : "The microphone is OFF. Nothing you say is heard.";
    talk.textContent = on ? "Done talking" : "Talk";
    talk.setAttribute("aria-pressed", String(on));
  }

  #playbackEnded(id: string, how: string) {
    this.#speaking.delete(id);
    if (this.#echo > -Infinity) report(`Meanwhile the microphone heard up to ${Math.round(this.#echo)} dB`);
    this.#echo = -Infinity;
    stop.disabled = this.#speaking.size === 0;
    report(`Speech ${how}`);
  }

  #releaseMicrophone() {
    this.#microphone?.release();
    this.#microphone = undefined;
  }

  #ended(end: SessionEnd) {
    this.#session = undefined;
    this.#lost = end.reason !== "closed";
    this.#setTalking(false);
    this.#releaseMicrophone();
    this.#idle(endings[end.reason]);
    report(`Ended: ${end.reason}`);
  }

  #idle(why: string) {
    status.textContent = why;
    connect.disabled = mode.disabled = false;
    connect.textContent = this.#lost ? "Reconnect" : "Connect";
    this.#comparison?.cut();
    disconnect.disabled = compare.disabled = talk.disabled = say.disabled = stop.disabled = true;
  }
}

declare global {
  interface Window {
    reportTurn: (turn: TurnReport) => boolean | undefined;
  }
}

const page = new TestPage();
window.reportTurn = turn => page.reportTurn(turn);
page.showMicrophoneProblem();
connect.addEventListener("click", () => void page.connect());
disconnect.addEventListener("click", () => page.disconnect());
talk.addEventListener("click", () => void page.toggleTalk());
drop.addEventListener("click", () => page.discard());
stop.addEventListener("click", () => page.stopSpeaking());
sensitivity.addEventListener("change", () => page.setSensitivity());
gain.addEventListener("change", () => page.changeGain());
compare.addEventListener("click", () => void page.guide());
measure.addEventListener("click", () => void page.measure());
element("speak", HTMLElement).addEventListener("submit", event => {
  event.preventDefault();
  page.speak();
});
