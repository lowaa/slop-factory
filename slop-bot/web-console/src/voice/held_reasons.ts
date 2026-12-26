import type { HeldFor } from "./held";

// Why something was held back, as the user reads it.
export const reasons: Record<HeldFor, string> = {
  brief: "Too short to be sure of.",
  made_up: "Sometimes written down when nobody said it.",
  distant: "Quieter than usual.",
  repeated: "You had just answered a question.",
  choice: "You had just asked for another conversation.",
  stop: "It may have been “Stop”.",
};
