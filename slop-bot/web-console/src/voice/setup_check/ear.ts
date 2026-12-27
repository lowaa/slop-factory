import type { OpenReason, Mode, Opening, VoiceTransport } from "@slop-factory/voice";

type Stream = ReturnType<VoiceTransport["open"]>;
type FromPage = Parameters<Stream["send"]>[0];
type ToPage = Stream["messages"] extends AsyncIterable<infer M> ? M : never;

// Quieter than this, there is nothing to hear in it: -50 dB, as for the player.
const AUDIBLE = 100;

// What became of a reply that was to be read aloud. waiting: it isn't heard yet.
// silent: it ended, and never was. cut: someone talked over it.
export type Sound = "waiting" | "playing" | "cut" | "over" | "silent";

export interface EarEvents {
  // Something was written down. levelDb is how loud it was, if known.
  wrote: (text: string, levelDb: number | undefined) => void;
  // The page says something of its own.
  announced: (text: string) => void;
  sounded: (sound: Sound) => void;
}

interface Playback {
  received: number;
  loud: boolean;
  playing: boolean;
  sent: boolean;
}

function isLoud(pcm: Uint8Array) {
  const samples = new DataView(pcm.buffer, pcm.byteOffset, pcm.byteLength);
  for (let at = 0; at + 1 < pcm.byteLength; at += 2) if (Math.abs(samples.getInt16(at, true)) >= AUDIBLE) return true;
  return false;
}

// Ear passes on all that goes between a page and Slop Voice, and notes how loud
// the user is and whether each reply is really heard, which a desk doesn't tell.
export class Ear implements VoiceTransport {
  private readonly transport: VoiceTransport;
  private readonly events: EarEvents;
  // How often what was being said was dropped.
  private drops = 0;

  constructor(transport: VoiceTransport, events: EarEvents) {
    this.transport = transport;
    this.events = events;
  }

  // dropUnwritten has nothing come of what was said so far and has no words yet.
  dropUnwritten() {
    this.drops++;
  }

  // wanted takes the words from an utterance that began before the last drop.
  private wanted(message: ToPage, begun: Map<number, number>): ToPage {
    if (message.kind === "speech_started") begun.set(message.utterance, this.drops);
    if (message.kind !== "transcript") return message;
    const late = (begun.get(message.utterance) ?? this.drops) < this.drops;
    if (message.final) begun.delete(message.utterance);
    return late ? { ...message, text: "", doubts: [] } : message;
  }

  open(options: { mode: Mode; reason: OpenReason; signal: AbortSignal }): Stream {
    const stream = this.transport.open(options);
    const playbacks = new Map<string, Playback>();
    const begun = new Map<number, number>();
    const { events } = this;
    const wanted = (message: ToPage) => this.wanted(message, begun);
    async function* messages() {
      for await (const each of stream.messages) {
        const message = wanted(each);
        received(events, playbacks, message);
        yield message;
      }
    }
    return {
      send: message => {
        sent(events, playbacks, message);
        stream.send(message);
      },
      finish: () => stream.finish(),
      messages: messages(),
    };
  }

  readiness(signal?: AbortSignal) {
    return this.transport.readiness(signal);
  }

  choices(signal?: AbortSignal) {
    return this.transport.choices(signal);
  }

  suggestNames(opening: Opening, signal?: AbortSignal) {
    return this.transport.suggestNames(opening, signal);
  }
}

function sent(events: EarEvents, playbacks: Map<string, Playback>, message: FromPage) {
  if (message.kind === "speak" && message.source === "announcement") events.announced(message.text);
  else if (message.kind === "speak") {
    playbacks.set(message.playbackId, { received: 0, loud: false, playing: false, sent: false });
    events.sounded("waiting");
  }
  const playback = "playbackId" in message && playbacks.get(message.playbackId);
  if (!playback) return;
  if (message.kind === "stop_playback") {
    playbacks.delete(message.playbackId);
    events.sounded(message.over ? "cut" : "over");
  } else if (message.kind === "playback_progress") {
    if (playback.loud && !playback.playing) {
      playback.playing = true;
      events.sounded("playing");
    }
    if (playback.sent && message.playedSamples >= playback.received) ended(events, playbacks, message.playbackId);
  }
}

function received(events: EarEvents, playbacks: Map<string, Playback>, message: ToPage) {
  if (message.kind === "transcript" && message.final && message.text.trim()) events.wrote(message.text.trim(), message.levelDb);
  const playback = "playbackId" in message && playbacks.get(message.playbackId);
  if (!playback) return;
  if (message.kind === "speech_audio") {
    playback.received += message.pcm.byteLength / 2;
    playback.loud ||= isLoud(message.pcm);
  } else if (message.kind === "playback_ended") {
    playback.sent = true;
    // What has come may still be playing.
    if (message.reason !== "finished" || !playback.received) ended(events, playbacks, message.playbackId);
  }
}

function ended(events: EarEvents, playbacks: Map<string, Playback>, playbackId: string) {
  const { playing } = playbacks.get(playbackId)!;
  playbacks.delete(playbackId);
  events.sounded(playing ? "over" : "silent");
}
