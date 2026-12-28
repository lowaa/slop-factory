// What a few whole utterances mean to the page itself. They are never sent to
// the agent. cancel: stop the agent's turn, and nothing else. quiet: stop reading
// aloud, which is all that a bare "stop" can safely mean. detail: say more of the reply last
// read aloud. If there was none, that is for the agent after all.
export type SpokenOrder = "cancel" | "quiet" | "detail";

const cancel = /^(cancel|stop) (the |this |that |my )?(current )?turn$/;
const quiet = /^(stop|cancel|quiet|be quiet|silence|shush|stop (it|talking|speaking|reading))$/;
const detail = /^(give me |can you give me |i want |tell me )?(some |a bit |a little )?more details?$/;

// The short ways to say that. They end the agent's turn only while there is one.
const shortly = /^cancel( (that|cancel))*$/;

const agreed = /^(yes|yeah|yep|yup|ok|okay|sure|right) (cancel|stop)( it| that| this| (the |this |that |my )?(current )?turn)?$/;

const refused = /^(no )?(don't|do not) (cancel|stop)( it| that| this| (the |this |that |my )?(current )?turn)?$/;

const plain = (text: string) => text.toLowerCase().replace(/\p{P}/gu, " ").trim().split(/\s+/).filter(word => word !== "please").join(" ");

export function spokenOrder(text: string): SpokenOrder | undefined {
  const words = plain(text);
  if (cancel.test(words)) return "cancel";
  if (detail.test(words)) return "detail";
  return quiet.test(words) ? "quiet" : undefined;
}

// mayCancel reports whether the words end the agent's turn, if one is running.
export function mayCancel(text: string) {
  const words = plain(text);
  return cancel.test(words) || shortly.test(words);
}

// agreesToCancel is for what is said once the page has asked whether to.
export function agreesToCancel(text: string) {
  const words = plain(text);
  return cancel.test(words) || agreed.test(words);
}

// refusesToCancel is a "no" to the same that names what not to do.
export const refusesToCancel = (text: string) => refused.test(text.toLowerCase().replace(/’/g, "'").replace(/[^\p{L}' ]/gu, " ").trim().replace(/\s+/g, " "));

// What "stop" and "stop talking" are misheard as. whole: nobody says this to an
// agent. start: they might, or go on after it, so it counts only as all of a request.
const misheard = { whole: /^start (talking|speaking|reading)$/, start: /^start$/ };

// mayBeStop reports whether the words may be a "stop" that was misheard.
export function mayBeStop(text: string, wholeRequest: boolean): boolean {
  const words = plain(text);
  return misheard.whole.test(words) || (wholeRequest && misheard.start.test(words));
}
