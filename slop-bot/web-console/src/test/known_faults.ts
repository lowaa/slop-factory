import type { VoiceBench } from "./voice";

// Something the Voice page still does that breaks a rule of its own.
export interface KnownFault {
  ticket: number;
  what: string;
  // Has it happen, and reports whether it did.
  happens: (b: VoiceBench) => Promise<boolean>;
}

// The one list of the rules that are known to be broken. A rule that is tested
// in every state may leave out only what is here, and whoever puts one right
// takes it off (known_faults.test.ts).
export const knownFaults: KnownFault[] = [];
