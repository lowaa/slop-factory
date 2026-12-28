import { isOfList } from "../command_question";
import { openQuestion } from "../desk";
import type { Context } from "./desk_chart";
import { openId } from "./question_region";
import { sourcesOf } from "./speech_region";
import type { At } from "./statechart";

// What the chart has yet to be told, as others know it.
export interface Beside {
  // A chat is open.
  chat: boolean;
  // Slop Voice can't write down what is said, or may not.
  deaf: boolean;
  // Nothing said over speech is to be heard.
  uninterrupted: boolean;
}

interface Now {
  at: At;
  context: Context;
}

export const isHandsFree = (at: At) => at.microphone === "hands_free" || at.microphone === "hearing";

const isSpeaking = ({ playing }: Context) => sourcesOf(playing).length > 0;

// What is asked is about the request, and the user hasn't heard it yet.
const mayGoOnWith = ({ command, doubtfulCancel, asked }: Context) => !command && !doubtfulCancel && !!asked?.asking;

// The question that is open is yet to be heard to its end.
const isBeingRead = (at: At) => at.question === "being_read" || at.question === "dying_away";
const awaitsEnd = (at: At) => at.question === "wording" || isBeingRead(at);

// isForAnswer reports whether what is said now answers the question: it was heard,
// and the page is silent.
export const isForAnswer = ({ at, context }: Now) => at.question === "open" && !isSpeaking(context);

// mayStop reports whether the open question is what is being heard, in a way that
// the user can stop. Whatever waits behind it doesn't count. It isn't among what is
// playing while the device still sounds its end, nor once the user talks over it,
// which is known just before that they do. Until its words are found, only an
// earlier reading of it is known.
export function mayStop({ at, context }: Now, { uninterrupted }: Pick<Beside, "uninterrupted">) {
  const { reading, playing } = context;
  const id = openId(context);
  return !!reading?.stoppable && isBeingRead(at) && reading.id === id && !uninterrupted && playing.findIndex(({ words }) => words.question === id) <= 0;
}

// listens is what a hands-free microphone does: it is on and heard, on and
// ignored, or off. It is open only while what it hears is wanted. A question may
// come while the user is already saying the next thing: they get to finish it,
// and to go on until they hear what is asked of what they said. Then it is off, if
// the answer can't be given aloud. If it can, the microphone is paused until the
// question has been heard, when it listens for the answer whenever the page is
// silent: a "yes" in whatever it says mustn't answer either.
export function listens(now: Now, beside: Beside): "yes" | "paused" | "no" {
  const { at, context } = now;
  if (!beside.chat || beside.deaf || context.muted || (context.away && !isOfList(context.command))) return "no";
  if (at.microphone === "hearing") return "yes";
  const open = openQuestion(context);
  if (!open || mayGoOnWith(context)) return "yes";
  if (!open.aloud) return "no";
  if (mayStop(now, beside)) return "yes";
  if (isSpeaking(context) || awaitsEnd(at)) return "paused";
  return at.question === "open" ? "yes" : "no";
}
