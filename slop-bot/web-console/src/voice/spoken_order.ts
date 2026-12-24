// What a few whole utterances mean to the page itself. They are never sent to
// the agent. cancel: stop the agent's turn. quiet: stop reading aloud, which
// is all that a bare "stop" can safely mean. detail: say more of the reply last
// read aloud. If there was none, that is for the agent after all.
export type SpokenOrder = "cancel" | "quiet" | "detail";

const cancel = /^(cancel|stop) (the |this |that |my )?(current )?turn$/;
const quiet = /^(stop|cancel|quiet|be quiet|silence|shush|stop (it|talking|speaking|reading))$/;
const detail = /^(give me |can you give me |i want |tell me )?(some |a bit |a little )?more details?$/;

export function spokenOrder(text: string): SpokenOrder | undefined {
  const words = text.toLowerCase().replace(/\p{P}/gu, " ").trim().split(/\s+/).filter(word => word !== "please").join(" ");
  if (cancel.test(words)) return "cancel";
  if (detail.test(words)) return "detail";
  return quiet.test(words) ? "quiet" : undefined;
}
