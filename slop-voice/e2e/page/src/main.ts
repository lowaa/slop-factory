import {
  ConnectVoiceTransport,
  Microphone,
  MicrophoneError,
  microphoneHelp,
  microphoneProblem,
  type Readiness,
  type SessionEnd,
  VoiceSession,
  WebAudioPlayer,
} from "@slop-factory/voice";
import "./index.scss";

function element<T extends HTMLElement>(id: string, kind: new () => T): T {
  const found = document.getElementById(id);
  if (!(found instanceof kind)) throw new Error(`the page has no ${id}`);
  return found;
}

const connect = element("connect", HTMLButtonElement);
const disconnect = element("disconnect", HTMLButtonElement);
const talk = element("talk", HTMLButtonElement);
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

class TestPage {
  // ?voice= is Slop Voice's address, when it isn't the page's own.
  readonly #transport = new ConnectVoiceTransport(new URLSearchParams(location.search).get("voice") ?? location.origin);
  #player: WebAudioPlayer | undefined;
  #session: VoiceSession | undefined;
  #microphone: Microphone | undefined;
  #talking = false;
  // Audio has arrived since talking began.
  #hearing = false;
  #lost = false;
  readonly #speaking = new Set<string>();

  async connect() {
    connect.disabled = true;
    status.textContent = "Connecting";
    this.#player ??= new WebAudioPlayer();
    await this.#player.unlock();
    const readiness = await this.#transport.readiness();
    if (readiness.status !== "ready") {
      this.#idle(unavailable[readiness.status]);
      return;
    }
    const session = new VoiceSession({
      transport: this.#transport,
      player: this.#player,
      onTranscript: t => report(`Transcript ${t.utterance}: ${t.text}`),
      onInputFailed: f => report(`Utterance ${f.utterance} failed: ${f.reason}`),
      onSpeechPrepared: e => report(`About to say: ${e.speechClass}`),
      onPlaybackEnded: e => this.#playbackEnded(e.playbackId, [e.reason, e.failure].filter(Boolean).join(": ")),
      onRenewed: () => report("Moved to a new stream"),
      onEnded: end => this.#ended(end),
    });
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
    talk.disabled = microphoneProblem() !== undefined;
  }

  disconnect() {
    this.#session?.close();
  }

  async toggleTalk() {
    if (this.#talking) {
      this.#setTalking(false);
      this.#session?.endInput();
      return;
    }
    try {
      this.#microphone ??= await Microphone.open({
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

  #hear(samples: Int16Array) {
    if (!this.#talking || !this.#session) return;
    this.#session.sendAudio(samples);
    if (this.#hearing || !this.#microphone) return;
    this.#hearing = true;
    const { echoCancellation, noiseSuppression } = this.#microphone.processing;
    report(`Listening, echo cancellation ${echoCancellation ? "on" : "off"}, noise suppression ${noiseSuppression ? "on" : "off"}`);
  }

  speak() {
    if (!this.#session) return;
    this.#speaking.add(this.#session.speak(reply.value));
    stop.disabled = false;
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
    this.#hearing = false;
    talk.textContent = on ? "Done talking" : "Talk";
    talk.setAttribute("aria-pressed", String(on));
  }

  #playbackEnded(id: string, how: string) {
    this.#speaking.delete(id);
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
    connect.disabled = false;
    connect.textContent = this.#lost ? "Reconnect" : "Connect";
    disconnect.disabled = talk.disabled = say.disabled = stop.disabled = true;
  }
}

const page = new TestPage();
page.showMicrophoneProblem();
connect.addEventListener("click", () => void page.connect());
disconnect.addEventListener("click", () => page.disconnect());
talk.addEventListener("click", () => void page.toggleTalk());
stop.addEventListener("click", () => page.stopSpeaking());
element("speak", HTMLElement).addEventListener("submit", event => {
  event.preventDefault();
  page.speak();
});
