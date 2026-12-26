import { createRoot } from "react-dom/client";
import "../index.scss";
import { Transcript } from "../transcript";
import type { TranscriptSource } from "../transcript_reader";
import { batch } from "./transcript";
import type { VoiceBench } from "./voice";
import { VoiceExample } from "./voice_example";
import { conversation } from "./voice_setup";

declare global {
  interface Window {
    bench: VoiceBench;
    // One more entry in the worker's transcript.
    write: (text: string) => void;
  }
}

const lines = (from: number, count: number) => Array.from({ length: count }, (_, i) => `Entry ${from + i}. ` + "It goes on for a few lines. ".repeat(5));

function worker(): TranscriptSource {
  const written: string[] = [];
  let wake: (() => void) | undefined;
  window.write = text => {
    written.push(text);
    wake?.();
  };
  return {
    page: () => Promise.resolve(batch(12n, lines(1, 12))),
    async *follow(signal, after) {
      let position = after.position;
      yield batch(position, []);
      while (!signal.aborted) {
        const text = written.shift();
        if (text !== undefined) yield batch(++position, [text]);
        else await new Promise<void>(resolve => { wake = resolve; }); // oxlint-disable-line no-await-in-loop -- the next one
      }
    },
  };
}

// One page on its own, for a test that needs a real phone's touches.
createRoot(document.getElementById("root")!).render(location.hash === "#transcript"
  ? <div className="workspace"><Transcript id="worker" source={worker()} /></div>
  : <VoiceExample set={conversation} made={bench => { window.bench = bench; }} />);
