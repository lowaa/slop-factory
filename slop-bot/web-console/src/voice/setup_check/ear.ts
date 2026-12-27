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

  constructor(transport: VoiceTransport, events: EarEvents) {
    this.transport = transport;
    this.events = events;
  }

  open(options: { mode: Mode; reason: OpenReason; signal: AbortSignal }): Stream {
    const stream = this.transport.open(options);
    const playbacks = new Map<string, Playback>();
    const { events } = this;
    async function* messages() {
      for await (const message of stream.messages) {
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
