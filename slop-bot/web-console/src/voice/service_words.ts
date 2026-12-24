import type { Destination } from "./services";

// How the page speaks of services, the same wherever it does.

export const serviceKinds: Record<Destination["kind"], string> = { transcription: "Writing down", synthesis: "Speaking", summary: "Shortening replies" };

export const sent: Record<Destination["kind"], string> = {
  transcription: "What your microphone records while you talk, and the names to listen for, go",
  synthesis: "The words to be spoken go",
  summary: "The agent’s replies go, with code and anything that looks like a secret taken out,",
};

export const going = ({ host, relayed }: Pick<Destination, "host" | "relayed">) => relayed ? `through ${host} on Slop Voice’s machine to a service elsewhere` : `to ${host}`;
