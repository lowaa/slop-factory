import { useState } from "react";
import type { MemoryStore } from "@slop-factory/storage";
import type { Connection } from "../model";
import { Example } from "./example";
import { snapshot } from "./fixtures";
import { VoiceBench } from "./voice";
import type { SetBench } from "./voice_setup";

export interface VoiceExampleProps {
  dark?: boolean;
  connection?: Partial<Connection>;
  path?: string;
  set?: SetBench;
  // What the tab has from before the page was loaded.
  storage?: MemoryStore;
}

// The Voice page on a bench of its own, which it gives to a story's play
// function as it is shown.
export function VoiceExample({ dark, connection, path = "/?view=voice&chat=7", set, storage, made }: VoiceExampleProps & { made: SetBench }) {
  const [desk] = useState(() => {
    const bench = new VoiceBench(storage);
    set?.(bench);
    made(bench);
    return bench.desk;
  });
  return <Example dark={dark} path={path} initial={{ state: "connected", snapshot, ...connection }} voice={desk} />;
}
