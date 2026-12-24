import { useState } from "react";
import { Example } from "./example";
import { snapshot } from "./fixtures";
import { VoiceBench } from "./voice";
import type { SetBench } from "./voice_setup";

export interface VoiceExampleProps {
  dark?: boolean;
  path?: string;
  set?: SetBench;
}

// The Voice page on a bench of its own, which it gives to a story's play
// function as it is shown.
export function VoiceExample({ dark, path = "/?view=voice&chat=7", set, made }: VoiceExampleProps & { made: SetBench }) {
  const [desk] = useState(() => {
    const bench = new VoiceBench();
    set?.(bench);
    made(bench);
    return bench.desk;
  });
  return <Example dark={dark} path={path} initial={{ state: "connected", snapshot }} voice={desk} />;
}
