import { microphoneHelp, type Readiness } from "@slop-factory/voice";
import { closed, type DeskState } from "./desk";

function unavailable(readiness: Readiness | undefined) {
  switch (readiness?.status) {
    case undefined: return "Checking whether voice is ready…";
    case "not_ready":
      return readiness.components.some(({ state }) => state === "failed") ? "Voice isn’t working on the server right now. It comes back here by itself once it is fixed."
        : "Voice is getting ready. It starts here by itself.";
    case "refused": return "Slop Voice didn’t accept this browser. Sign in to it, then come back.";
    case "unreachable": return "Can’t reach Slop Voice. It may be down, need you to sign in again, or not allow this address. This page keeps trying.";
    default: return undefined;
  }
}

const closures: Record<NonNullable<ReturnType<typeof closed>>, string> = {
  archived: "This conversation is archived. Unarchive it in Conversations to go on.",
  read_only: "This conversation’s workspace isn’t available, so it is read only.",
  gone: "This conversation isn’t available any more.",
};

// What keeps the user from talking, if anything does.
export function blockage(state: DeskState) {
  const closure = closed(state);
  if (closure) return closures[closure];
  const voice = state.voice === "open" ? undefined : unavailable(state.readiness);
  if (state.cutOff) return `Can’t reach Slop-bot${voice ? " or Slop Voice" : ""}. The agent goes on with its work, and this page keeps trying.`;
  if (state.microphone) return microphoneHelp[state.microphone];
  return voice && (state.voice === "lost" ? "The connection to Slop Voice was lost. " : "") + voice;
}
