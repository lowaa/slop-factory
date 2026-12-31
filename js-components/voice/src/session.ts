import { Link } from "./link.ts";
import type { Player } from "./player.ts";
import { INPUT_RATE, toBytes } from "./pcm.ts";
import { Recent } from "./recent.ts";
import {
  type Doubt,
  type Listening,
  type Mode,
  type OpenReason,
  type PlaybackEndReason,
  type Sensitivity,
  type ServerMessage,
  type Speech,
  type SpeechClass,
  StreamError,
  type TurnReport,
  type VoiceTransport,
} from "./transport.ts";

const RETRY_RENEWAL_MS = 10_000;
// What an open microphone gives a new stream of what the last one had: it may
// hold the start of a word that the server hadn't noticed yet.
const OVERLAP_SAMPLES = INPUT_RATE;
// The part of it that is still of use once an utterance is over: less than
// the pause that ended it.
const PAUSE_SAMPLES = INPUT_RATE / 5;

// What a session's end leaves to do. closed: the page asked. lost and
// failed: start another as a "recovery". refused: sign in first.
export type SessionEnd = { reason: "closed" | "lost" | "refused" | "failed"; detail: string };

export type SessionEvents = {
  // Utterances are counted from 1 over the whole session.
  // If there are doubts, ask the user before acting on the text. A dictation
  // has none, as it is never to be acted on by itself.
  // spokenAt is when its last sound was, by performance.now(), if known.
  // speechMs is how long there was speech in them, and levelDb how loud it was:
  // see UsualLevel. sureToAnswer is as in ServerMessage.
  onTranscript?: (t: { utterance: number; text: string; final: boolean; doubts: Doubt[]; spokenAt: number | undefined; speechMs: number | undefined; levelDb: number | undefined; sureToAnswer: boolean }) => void;
  // Not with push-to-talk, where the page knows.
  onSpeechStarted?: (e: { utterance: number }) => void;
  // The speaker has finished, and the transcript is on its way. A dictation's
  // comes after endInput alone, with 0 if nothing was said since the last
  // stream was opened.
  onTurnEnded?: (e: { utterance: number }) => void;
  onInputDiscarded?: (e: { utterance: number }) => void;
  // reason is a fixed code; "disconnected" is this package's own. Utterance 0
  // means that nothing can be heard: turn the microphone off.
  onInputFailed?: (f: { utterance: number; reason: string }) => void;
  // Before any of its audio. Stop the playback if this isn't wanted now.
  // fallback is why the summary failed, or blank: only what must be heard is said.
  onSpeechPrepared?: (e: { playbackId: string; speechClass: SpeechClass; fallback: string }) => void;
  // The user began to hear it at that time, by performance.now(), device
  // included. waited is what kept it back: the user, by talking, or other speech.
  onAudible?: (e: { playbackId: string; at: number; waited: "user" | "speech" | undefined }) => void;
  // finished means heard to the end, not only sent. interrupted: the user
  // talked over it. The device may go on for silentInMs with what it has.
  onPlaybackEnded?: (e: { playbackId: string; reason: PlaybackEndReason; failure: string; silentInMs: number }) => void;
  // The session has moved to a new stream. Nothing needs doing.
  onRenewed?: () => void;
  // The last event. Release the microphone here.
  onEnded?: (end: SessionEnd) => void;
};

export type SessionOptions = SessionEvents & { mode: Mode; transport: VoiceTransport; player: Player };

type Playback = { link: Link; received: number; played: number; sent: boolean; askedAt: number; waited: "user" | "speech" | undefined };

// VoiceSession is one conversation, over as many streams as it takes: a
// stream lasts half an hour at most, and the next is opened before then.
export class VoiceSession {
  readonly #options: SessionOptions;
  readonly #playbacks = new Map<string, Playback>();
  // Utterances with no transcript yet, and the stream each was sent on. With
  // push-to-talk one is here once it has ended.
  readonly #awaited = new Map<number, Link>();
  // When the last sound was of those whose turn is over.
  readonly #spokenAt = new Map<number, number>();
  // Left behind by a renewal, until their transcripts are in.
  readonly #draining = new Set<Link>();
  #current: Link | undefined;
  #next: Link | undefined;
  #renewal: ReturnType<typeof setTimeout> | undefined;
  #opening: { resolve: () => void; reject: (err: StreamError) => void } | undefined;
  #utterances = 0;
  #spoken = 0;
  // Push-to-talk's button.
  #speaking: "no" | "yes" | "cut_short" = "no";
  // The button was let go, and the last of what was said is still to be sent.
  #lastOf: Link | undefined;
  // An open microphone, and the utterance the server hears in it.
  #open = false;
  #hearing: number | undefined;
  // Hands-free alone.
  #sensitivity: Sensitivity = "normal";
  #listening: Listening | undefined;
  // A dictation has been ended, and the server hasn't said so yet.
  #ending = false;
  readonly #recent = new Recent(OVERLAP_SAMPLES);
  // Discarded here, whatever the server has yet to say of them.
  readonly #dropped = new Set<number>();
  #state: "new" | "open" | "ended" = "new";

  constructor(options: SessionOptions) {
    this.#options = options;
    options.player.onProgress = (id, samples) => this.#progress(id, samples);
    options.player.onAudible = (id, agoMs) => this.#audible(id, agoMs);
  }

  // start resolves when the server is ready, and throws a StreamError if it
  // never is. A browser hides why it was refused: transport.readiness() says.
  start(reason: Exclude<OpenReason, "renewal"> = "first"): Promise<void> {
    if (this.#opening || this.#state !== "new") throw new Error("a voice session starts once");
    return new Promise((resolve, reject) => {
      this.#opening = { resolve, reject };
      this.#openNext(reason);
    });
  }

  // sendAudio is more of what the microphone hears.
  sendAudio(samples: Int16Array) {
    if (!samples.length || !this.#current || this.#speaking === "cut_short") return;
    if (this.#options.mode !== "push_to_talk") {
      this.#open = true;
      this.#recent.add(samples);
      this.#current.sendInput({ kind: "input_audio", pcm: toBytes(samples) });
      return;
    }
    if (this.#speaking === "no") {
      this.#sendLast();
      this.#speaking = "yes";
      this.#utterances++;
      this.#holdUp();
    }
    this.#current.sendInput({ kind: "input_audio", pcm: toBytes(samples) });
  }

  // endInput says that the microphone is off: what was being said is
  // transcribed. With push-to-talk it returns the utterance's number, and last is
  // the end of it, if the microphone has yet to give that. It mustn't reject.
  endInput(last?: Promise<Int16Array[]>): number | undefined {
    if (this.#open) {
      this.#close();
      this.#ending = this.#options.mode === "dictation" && this.#current !== undefined;
      this.#current?.sendInput({ kind: "end_of_input" });
      return undefined;
    }
    const was = this.#speaking;
    this.#speaking = "no";
    if (was === "no" || !this.#current) return undefined;
    if (was === "yes") this.#awaited.set(this.#utterances, this.#current);
    this.#lastOf = this.#current;
    const utterance = this.#utterances;
    if (last && was === "yes") void last.then(pieces => { if (utterance === this.#utterances) this.#sendLast(pieces); });
    // Of one cut short too: the server ignores the rest of it until its end.
    else this.#sendLast();
    return was === "yes" ? utterance : undefined;
  }

  // sendLast ends the utterance whose button was let go, if that is still to be done.
  #sendLast(pieces: Int16Array[] = []) {
    const link = this.#lastOf;
    this.#lastOf = undefined;
    if (!link) return;
    for (const samples of pieces) if (samples.length) link.sendInput({ kind: "input_audio", pcm: toBytes(samples) });
    link.sendInput({ kind: "end_of_input" });
    this.#maybeSwitch();
  }

  // discardInput says that the microphone is off, and drops what was being
  // said. Of a dictation that is all that has no transcript yet.
  discardInput() {
    if (this.#open) {
      this.#close();
      if (this.#hearing !== undefined) this.#dropped.add(this.#hearing);
      if (this.#options.mode === "dictation") for (const utterance of this.#awaited.keys()) this.#dropped.add(utterance);
    } else if (this.#speaking === "no") {
      return;
    } else if (this.#speaking === "yes" && this.#current) {
      this.#awaited.set(this.#utterances, this.#current);
      this.#dropped.add(this.#utterances);
    }
    this.#speaking = "no";
    this.#current?.sendInput({ kind: "discard_input" });
    this.#maybeSwitch();
  }

  // setSensitivity is how readily the user is heard over speech.
  setSensitivity(sensitivity: Sensitivity) {
    this.#sensitivity = sensitivity;
    for (const link of [this.#current, this.#next]) if (link) this.#tellSensitivity(link);
  }

  #tellSensitivity(link: Link) {
    if (this.#options.mode === "hands_free") link.send({ kind: "set_sensitivity", sensitivity: this.#sensitivity });
  }

  // setListening is how to hear what is said from the next utterance on.
  setListening(listening: Listening) {
    this.#listening = listening;
    for (const link of [this.#current, this.#next]) link?.send({ kind: "set_listening", ...listening });
  }

  // speak says what matters of text after whatever is already being said, and
  // once the user has finished talking.
  speak(text: string, voice = "", { source = "reply", options = {}, ...rest }: Partial<Omit<Speech, "text">> = {}): string {
    // Not a UUID: a browser makes those only on a secure page.
    const playbackId = `playback-${++this.#spoken}`;
    if (this.#current) {
      const talking = this.#speaking !== "no" || this.#hearing !== undefined;
      const waited = talking ? "user" : this.#playbacks.size ? "speech" : undefined;
      this.#playbacks.set(playbackId, { link: this.#current, received: 0, played: 0, sent: false, askedAt: performance.now(), waited });
      this.#current.send({ kind: "speak", playbackId, voice, source, text, options, ...rest });
    } else {
      // Later, as the caller doesn't know the id yet.
      queueMicrotask(() => this.#options.onPlaybackEnded?.({ playbackId, reason: "failed", failure: "disconnected", silentInMs: 0 }));
    }
    return playbackId;
  }

  // stopPlayback silences it at once, whatever the server has yet to hear.
  stopPlayback(playbackId: string) {
    const playback = this.#playbacks.get(playbackId);
    if (!playback) return;
    playback.link.send({ kind: "stop_playback", playbackId });
    this.#endPlayback(playbackId, "stopped");
  }

  // reportTurn is for the server's metrics. It reports whether there was an
  // open stream to a server that wants it.
  reportTurn(report: TurnReport): boolean {
    if (!this.#current?.takesTimings) return false;
    this.#current.send({ kind: "turn_report", ...report });
    return true;
  }

  close() {
    this.#end({ reason: "closed", detail: "" });
  }

  #openNext(reason: OpenReason) {
    clearTimeout(this.#renewal);
    this.#next = new Link({
      transport: this.#options.transport,
      mode: this.#options.mode,
      reason,
      onReady: (link, ready) => {
        link.renewAfterMs = ready.renewAfterMs;
        this.#maybeSwitch();
      },
      onMessage: (link, message) => this.#take(link, message),
      onEnd: (link, error) => this.#linkEnded(link, error),
    });
    if (this.#sensitivity !== "normal") this.#tellSensitivity(this.#next); // which a stream begins with
    if (this.#listening) this.#next.send({ kind: "set_listening", ...this.#listening });
  }

  // safeToSwitch: a stream can't take over an utterance or a playback that
  // another has begun. The transcripts still to come are waited for apart.
  get #safeToSwitch() {
    if (this.#speaking === "yes" || this.#lastOf || this.#hearing !== undefined || this.#ending || this.#playbacks.size > 0) return false;
    // Moving discards what the server is hearing, which for a dictation would
    // take in the pieces it is still transcribing.
    return this.#options.mode !== "dictation" || this.#awaited.size === 0;
  }

  #close() {
    this.#open = false;
    this.#recent.clear();
  }

  #maybeSwitch() {
    const next = this.#next;
    if (!next?.isReady || (this.#current && !this.#safeToSwitch)) return;
    const old = this.#current;
    this.#next = undefined;
    this.#current = next;
    next.before = this.#utterances;
    this.#renewal = setTimeout(() => this.#openNext("renewal"), next.renewAfterMs);
    if (this.#open) {
      old?.sendInput({ kind: "discard_input" });
      const recent = this.#recent.samples();
      if (recent.length) next.sendInput({ kind: "input_audio", pcm: toBytes(recent) });
    }
    if (old) {
      this.#draining.add(old);
      this.#drain();
    }
    if (this.#state === "new") {
      this.#state = "open";
      this.#opening?.resolve();
    } else {
      this.#options.onRenewed?.();
    }
  }

  #drain() {
    const wanted = new Set(this.#awaited.values());
    for (const link of this.#draining) {
      if (wanted.has(link)) continue;
      this.#draining.delete(link);
      link.finish();
    }
  }

  // knows reports whether link is where the utterance was begun. A stream left
  // behind may have begun one that its successor counts as its own.
  #knows(link: Link, utterance: number) {
    return this.#options.mode === "push_to_talk" || this.#awaited.get(link.before + utterance) === link;
  }

  #take(link: Link, message: ServerMessage) {
    switch (message.kind) {
      case "transcript":
        if (this.#knows(link, message.utterance)) this.#transcribed(link, message);
        break;
      case "input_failed":
        this.#serverFailed(link, message);
        break;
      case "speech_started":
        this.#speechStarted(link, link.before + message.utterance);
        break;
      case "turn_ended":
        this.#noteSpoken(link, message);
        if (link === this.#current) this.#turnEnded(message.utterance && link.before + message.utterance);
        break;
      case "input_discarded":
        if (message.utterance && this.#knows(link, message.utterance)) this.#settled(link.before + message.utterance);
        break;
      case "speech_prepared":
        this.#prepared(message);
        break;
      case "speech_audio":
        this.#play(message);
        break;
      case "playback_ended":
        this.#playbackEnded(message);
        break;
    }
  }

  #noteSpoken(link: Link, { utterance, lastSpeechSample }: Extract<ServerMessage, { kind: "turn_ended" }>) {
    const at = lastSpeechSample === undefined || !this.#knows(link, utterance) ? undefined : link.capturedAt(lastSpeechSample);
    if (at !== undefined) this.#spokenAt.set(link.before + utterance, at);
  }

  #transcribed(link: Link, message: Extract<ServerMessage, { kind: "transcript" }>) {
    const utterance = link.before + message.utterance;
    const { text, final, doubts, speechMs, levelDb, sureToAnswer = false } = message;
    const spokenAt = this.#spokenAt.get(utterance); // which settling forgets
    if (final && this.#settled(utterance)) return;
    if (this.#dropped.has(utterance)) return;
    this.#options.onTranscript?.({ utterance, text, final, doubts, spokenAt, speechMs, levelDb, sureToAnswer });
  }

  #speechStarted(link: Link, utterance: number) {
    // The next stream has this too, from the overlap.
    if (link !== this.#current) return;
    this.#utterances = this.#hearing = utterance;
    this.#awaited.set(utterance, link);
    if (this.#options.mode === "hands_free") this.#giveWay(link, utterance);
    this.#holdUp();
    this.#options.onSpeechStarted?.({ utterance });
  }

  // holdUp marks the speech that the user, by talking, has wait.
  #holdUp() {
    for (const playback of this.#playbacks.values()) playback.waited = "user";
  }

  // giveWay is silent for the user, who may be talking over a playback. That
  // one is over, and the rest wait.
  #giveWay(link: Link, utterance: number) {
    const { player } = this.#options;
    const playbackId = player.hold();
    if (playbackId === undefined || !this.#playbacks.has(playbackId)) return;
    link.send({ kind: "stop_playback", playbackId, over: { utterance: utterance - link.before, silentInMs: player.lagMs } });
    this.#endPlayback(playbackId, "interrupted");
  }

  #turnEnded(utterance: number) {
    this.#ending = false;
    if (this.#dropped.has(utterance)) return;
    if (this.#options.mode === "hands_free" && utterance === this.#hearing) this.#heard();
    this.#options.onTurnEnded?.({ utterance });
    this.#maybeSwitch();
  }

  #heard() {
    this.#hearing = undefined;
    this.#recent.keep(PAUSE_SAMPLES);
    if (this.#options.mode === "hands_free") this.#options.player.resume();
  }

  // settled is done with an utterance, and reports whether it was discarded.
  #settled(utterance: number) {
    const known = this.#awaited.delete(utterance);
    this.#spokenAt.delete(utterance);
    if (utterance === this.#hearing) this.#heard();
    const dropped = this.#dropped.delete(utterance);
    if (dropped && known) this.#options.onInputDiscarded?.({ utterance });
    this.#drain();
    this.#maybeSwitch();
    return dropped;
  }

  #serverFailed(link: Link, { utterance, reason }: Extract<ServerMessage, { kind: "input_failed" }>) {
    if (utterance === 0) this.#options.onInputFailed?.({ utterance, reason });
    else if (this.#knows(link, utterance)) this.#inputFailed(link.before + utterance, reason);
  }

  #inputFailed(utterance: number, reason: string) {
    // It may fail while still being said: the rest of it isn't wanted.
    if (utterance === this.#utterances && this.#speaking === "yes") this.#speaking = "cut_short";
    if (!this.#settled(utterance)) this.#options.onInputFailed?.({ utterance, reason });
  }

  #prepared({ playbackId, speechClass, fallback }: Extract<ServerMessage, { kind: "speech_prepared" }>) {
    if (!this.#playbacks.has(playbackId)) return; // stopped meanwhile
    this.#options.onSpeechPrepared?.({ playbackId, speechClass, fallback });
  }

  #play({ playbackId, pcm }: Extract<ServerMessage, { kind: "speech_audio" }>) {
    const playback = this.#playbacks.get(playbackId);
    if (!playback) return; // stopped, and this was on its way
    playback.received += pcm.byteLength / 2;
    this.#options.player.play(playbackId, pcm);
  }

  #playbackEnded({ playbackId, reason, failure }: Extract<ServerMessage, { kind: "playback_ended" }>) {
    const playback = this.#playbacks.get(playbackId);
    if (!playback) return;
    if (reason !== "finished") {
      this.#endPlayback(playbackId, reason, failure);
      return;
    }
    playback.sent = true;
    if (playback.played >= playback.received) this.#endPlayback(playbackId, "finished");
  }

  #progress(playbackId: string, playedSamples: number) {
    const playback = this.#playbacks.get(playbackId);
    if (!playback) return;
    playback.played = playedSamples;
    playback.link.send({ kind: "playback_progress", playbackId, playedSamples, outputDelayMs: this.#options.player.knownLagMs });
    if (playback.sent && playedSamples >= playback.received) this.#endPlayback(playbackId, "finished");
  }

  #audible(playbackId: string, agoMs: number) {
    const playback = this.#playbacks.get(playbackId);
    if (!playback) return;
    const { link, askedAt, waited } = playback;
    const at = performance.now() - agoMs;
    if (!waited && link.takesTimings) link.send({ kind: "playback_audible", playbackId, afterMs: at - askedAt });
    this.#options.onAudible?.({ playbackId, at, waited });
  }

  #endPlayback(playbackId: string, reason: PlaybackEndReason, failure = "") {
    this.#playbacks.delete(playbackId);
    this.#options.player.stop(playbackId);
    this.#options.onPlaybackEnded?.({ playbackId, reason, failure, silentInMs: reason === "finished" ? 0 : this.#options.player.lagMs });
    this.#maybeSwitch();
  }

  #linkEnded(link: Link, error: StreamError) {
    if (link === this.#next) {
      this.#next = undefined;
      if (this.#current) {
        this.#renewal = setTimeout(() => this.#openNext("renewal"), RETRY_RENEWAL_MS);
      } else {
        this.#end({ reason: error.failure === "limit" ? "failed" : error.failure, detail: error.message }, error);
      }
      return;
    }
    const wasCurrent = link === this.#current;
    if (wasCurrent) {
      this.#current = undefined;
      this.#ending = false;
    }
    this.#draining.delete(link);
    this.#abandon(link);
    // Abandoning the last playback may have let the next stream take over.
    if (!wasCurrent || this.#current || this.#state === "ended") return;
    if (this.#next) this.#maybeSwitch();
    else if (error.failure === "limit") this.#openNext("renewal");
    else this.#end({ reason: error.failure, detail: error.message });
  }

  // abandon reports what was under way on link, which nothing will finish.
  #abandon(link: Link | undefined) {
    if (this.#speaking === "yes" && link !== undefined && !this.#current) this.#inputFailed(this.#utterances, "disconnected");
    for (const [utterance, on] of this.#awaited) {
      if (on === link) this.#inputFailed(utterance, "disconnected");
    }
    for (const [playbackId, { link: on }] of this.#playbacks) {
      if (on === link) this.#endPlayback(playbackId, "failed", "disconnected");
    }
  }

  #end(end: SessionEnd, error = new StreamError("lost", "The voice session was closed.")) {
    if (this.#state === "ended") return;
    const { onEnded, player } = this.#options;
    const opening = this.#state === "new" ? this.#opening : undefined;
    this.#state = "ended";
    clearTimeout(this.#renewal);
    const links = [this.#current, this.#next, ...this.#draining];
    this.#current = this.#next = undefined;
    for (const link of links) link?.close();
    for (const link of new Set(links)) this.#abandon(link);
    player.stopAll();
    if (opening) opening.reject(error);
    else onEnded?.(end);
  }
}
