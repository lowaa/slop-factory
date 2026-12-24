// What a few whole utterances mean to the page itself. They are never sent to
// the agent. cancel: stop the agent's turn. quiet: stop reading aloud, which
// is all that a bare "stop" can safely mean.
export type SpokenOrder = "cancel" | "quiet";

const cancel = /^(cancel|stop) (the |this |that |my )?(current )?turn$/;
const quiet = /^(stop|cancel|quiet|be quiet|silence|shush|stop (it|talking|speaking|reading))$/;

export function spokenOrder(text: string): SpokenOrder | undefined {
  const words = text.toLowerCase().replace(/\p{P}/gu, " ").trim().split(/\s+/).filter(word => word !== "please").join(" ");
  if (cancel.test(words)) return "cancel";
  return quiet.test(words) ? "quiet" : undefined;
}
