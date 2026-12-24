import { Link } from "./link.ts";
import { toBytes } from "./pcm.ts";
import type { Player } from "./player.ts";
import {
  type OpenReason,
  type PlaybackEndReason,
  type ServerMessage,
  type Speech,
  type SpeechClass,
  StreamError,
  type VoiceTransport,
} from "./transport.ts";

const RETRY_RENEWAL_MS = 10_000;

// What a session's end leaves to do. closed: the page asked. lost and
// failed: start another as a "recovery". refused: sign in first.
export type SessionEnd = { reason: "closed" | "lost" | "refused" | "failed"; detail: string };

export type SessionEvents = {
  // Utterances are counted from 1 over the whole session.
  onTranscript?: (t: { utterance: number; text: string; final: boolean }) => void;
  // reason is a fixed code; "disconnected" is this package's own.
  onInputFailed?: (f: { utterance: number; reason: string }) => void;
  // Before any of its audio. Stop the playback if this isn't wanted now.
  // fallback is why the summary failed, or blank: only what must be heard is said.
  onSpeechPrepared?: (e: { playbackId: string; speechClass: SpeechClass; fallback: string }) => void;
  // finished means heard to the end, not only sent.
  onPlaybackEnded?: (e: { playbackId: string; reason: PlaybackEndReason; failure: string }) => void;
  // The session has moved to a new stream. Nothing needs doing.
  onRenewed?: () => void;
  // The last event. Release the microphone here.
  onEnded?: (end: SessionEnd) => void;
};

export type SessionOptions = SessionEvents & { transport: VoiceTransport; player: Player };

type Playback = { link: Link; received: number; played: number; sent: boolean };

// VoiceSession is one conversation, over as many streams as it takes: a
// stream lasts half an hour at most, and the next is opened before then.
export class VoiceSession {
  readonly #options: SessionOptions;
  readonly #playbacks = new Map<string, Playback>();
  // Ended utterances with no transcript yet, and the stream each was sent on.
  readonly #awaited = new Map<number, Link>();
  // Left behind by a renewal, until their transcripts are in.
  readonly #draining = new Set<Link>();
  #current: Link | undefined;
  #next: Link | undefined;
  #renewal: ReturnType<typeof setTimeout> | undefined;
  #opening: { resolve: () => void; reject: (err: StreamError) => void } | undefined;
  #utterances = 0;
  #spoken = 0;
  #speaking: "no" | "yes" | "cut_short" = "no";
  #state: "new" | "open" | "ended" = "new";

  constructor(options: SessionOptions) {
    this.#options = options;
    options.player.onProgress = (id, samples) => this.#progress(id, samples);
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

  // sendAudio is more of the utterance, or the start of the next.
  sendAudio(samples: Int16Array) {
    if (!samples.length || !this.#current || this.#speaking === "cut_short") return;
    if (this.#speaking === "no") {
      this.#speaking = "yes";
      this.#utterances++;
    }
    this.#current.sendAudio(toBytes(samples));
  }

  // endInput asks for the utterance's transcript, and returns its number.
  endInput(): number | undefined {
    const was = this.#speaking;
    this.#speaking = "no";
    if (was === "no" || !this.#current) return undefined;
    // Of one cut short too: the server ignores the rest of it until this.
    this.#current.send({ kind: "end_of_input" });
    if (was === "yes") this.#awaited.set(this.#utterances, this.#current);
    this.#maybeSwitch();
    return was === "yes" ? this.#utterances : undefined;
  }

  // speak says what matters of text after whatever is already being said.
  speak(text: string, voice = "", { source = "reply", options = {} }: Partial<Omit<Speech, "text">> = {}): string {
    // Not a UUID: a browser makes those only on a secure page.
    const playbackId = `playback-${++this.#spoken}`;
    if (this.#current) {
      this.#playbacks.set(playbackId, { link: this.#current, received: 0, played: 0, sent: false });
      this.#current.send({ kind: "speak", playbackId, voice, source, text, options });
    } else {
      // Later, as the caller doesn't know the id yet.
      queueMicrotask(() => this.#options.onPlaybackEnded?.({ playbackId, reason: "failed", failure: "disconnected" }));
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

  close() {
    this.#end({ reason: "closed", detail: "" });
  }

  #openNext(reason: OpenReason) {
    clearTimeout(this.#renewal);
    this.#next = new Link({
      transport: this.#options.transport,
      reason,
      onReady: (link, ready) => {
        link.renewAfterMs = ready.renewAfterMs;
        this.#maybeSwitch();
      },
      onMessage: (link, message) => this.#take(link, message),
      onEnd: (link, error) => this.#linkEnded(link, error),
    });
  }

  // safeToSwitch: a stream can't take over an utterance or a playback that
  // another has begun. The transcripts still to come are waited for apart.
  get #safeToSwitch() {
    return this.#speaking !== "yes" && this.#playbacks.size === 0;
  }

  #maybeSwitch() {
    const next = this.#next;
    if (!next?.isReady || (this.#current && !this.#safeToSwitch)) return;
    const old = this.#current;
    this.#next = undefined;
    this.#current = next;
    next.before = this.#utterances;
    this.#renewal = setTimeout(() => this.#openNext("renewal"), next.renewAfterMs);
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

  #take(link: Link, message: ServerMessage) {
    switch (message.kind) {
      case "transcript":
        this.#transcribed(link, message);
        break;
      case "input_failed":
        this.#inputFailed(link.before + message.utterance, message.reason);
        break;
      case "speech_prepared":
        // Not of one that was stopped meanwhile.
        if (this.#playbacks.has(message.playbackId)) {
          const { playbackId, speechClass, fallback } = message;
          this.#options.onSpeechPrepared?.({ playbackId, speechClass, fallback });
        }
        break;
      case "speech_audio": {
        const playback = this.#playbacks.get(message.playbackId);
        if (!playback) return; // stopped, and this was on its way
        playback.received += message.pcm.byteLength / 2;
        this.#options.player.play(message.playbackId, message.pcm);
        break;
      }
      case "playback_ended":
        this.#playbackEnded(message);
        break;
    }
  }

  #transcribed(link: Link, message: Extract<ServerMessage, { kind: "transcript" }>) {
    const utterance = link.before + message.utterance;
    if (message.final) this.#awaited.delete(utterance);
    this.#options.onTranscript?.({ utterance, text: message.text, final: message.final });
    this.#drain();
  }

  #inputFailed(utterance: number, reason: string) {
    // It may fail while still being said: the rest of it isn't wanted.
    if (utterance === this.#utterances && this.#speaking === "yes") this.#speaking = "cut_short";
    this.#awaited.delete(utterance);
    this.#options.onInputFailed?.({ utterance, reason });
    this.#drain();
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
    playback.link.send({ kind: "playback_progress", playbackId, playedSamples });
    if (playback.sent && playedSamples >= playback.received) this.#endPlayback(playbackId, "finished");
  }

  #endPlayback(playbackId: string, reason: PlaybackEndReason, failure = "") {
    this.#playbacks.delete(playbackId);
    this.#options.player.stop(playbackId);
    this.#options.onPlaybackEnded?.({ playbackId, reason, failure });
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
    if (wasCurrent) this.#current = undefined;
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
