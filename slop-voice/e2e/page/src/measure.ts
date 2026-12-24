import { OUTPUT_RATE, WebAudioPlayer } from "@slop-factory/voice";

const FRAME = 512; // samples, as the server's detector has them

// levels is how loud each frame is, in dB below the loudest there is: what the
// server compares with its sensitivity.
export function levels(samples: Int16Array) {
  const all: number[] = [];
  for (let from = 0; from < samples.length; from += FRAME) {
    const frame = samples.subarray(from, from + FRAME);
    all.push(10 * Math.log10(frame.reduce((sum, s) => sum + (s / 32768) ** 2, 0) / frame.length));
  }
  return all;
}

export const loudest = (samples: Int16Array) => Math.max(...levels(samples));

function tone(seconds: number) {
  const pcm = new Int16Array(seconds * OUTPUT_RATE);
  for (let i = 0; i < pcm.length; i++) pcm[i] = 16_000 * Math.sin(2 * Math.PI * 1000 * i / OUTPUT_RATE);
  return new Uint8Array(pcm.buffer);
}

export const pause = (ms: number) => new Promise(resolve => { setTimeout(resolve, ms); });

// timeToSilence plays a tone through the player that speech goes through, and
// times how long after stopping it the microphone, with nothing cancelled,
// last hears it. That has the microphone's own delay in it too, so the speaker
// was silent sooner. reported is what the browser says of the speaker.
export async function timeToSilence(): Promise<{ heard: number | undefined; reported: number }> {
  const stream = await navigator.mediaDevices.getUserMedia({
    audio: { echoCancellation: false, noiseSuppression: false, autoGainControl: false },
  });
  const ears = new AudioContext();
  const player = new WebAudioPlayer();
  try {
    await Promise.all([ears.resume(), player.unlock()]);
    const listen = ears.createAnalyser();
    listen.fftSize = 256;
    ears.createMediaStreamSource(stream).connect(listen);
    const wave = new Float32Array(listen.fftSize);
    const level = () => {
      listen.getFloatTimeDomainData(wave);
      return Math.hypot(...wave);
    };
    const most = async (ms: number) => {
      let peak = 0;
      for (const until = performance.now() + ms; performance.now() < until; await pause(2)) peak = Math.max(peak, level()); // oxlint-disable-line no-await-in-loop -- one look at a time
      return peak;
    };
    const quiet = await most(500);
    player.play("tone", tone(3));
    await pause(1000);
    const loud = await most(500);
    if (loud < 4 * quiet) return { heard: undefined, reported: 0 };
    const reported = Math.round(player.lagMs);
    const stopped = performance.now();
    player.stop("tone");
    let last = stopped;
    while (performance.now() < stopped + 1000) {
      if (level() > (quiet + loud) / 4) last = performance.now();
      await pause(2); // oxlint-disable-line no-await-in-loop -- one look at a time
    }
    return { heard: Math.round(last - stopped), reported };
  } finally {
    for (const track of stream.getTracks()) track.stop();
    await Promise.all([ears.close(), player.close()]);
  }
}
