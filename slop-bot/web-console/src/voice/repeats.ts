import { parseAnswer } from "./phrases";
import type { VoiceMessage } from "./voice_chat";

// Long enough to hear what the page made of an answer, such as the name of the
// chat it went to, and to wonder whether it was taken.
const AGAIN_WITHIN_MS = 15_000;

// Not the one inside a link.
const asking = /[?？؟](?![\p{L}\p{N}])/u;

// asksSomething reports whether the agent waits for an answer. A question that
// the user has said something to since has had its answer.
function asksSomething(messages: readonly VoiceMessage[]) {
  const last = messages.findLast(({ role }) => role !== "system");
  return last?.role === "assistant" && asking.test(last.text);
}

export function isYesOrNo(text: string) {
  const is = parseAnswer(text)?.is;
  return is === "yes" || is === "no";
}

// Repeats tells when a "yes" or "no" may be the last answer said again, by
// someone who couldn't tell that the page had taken it.
export class Repeats {
  private answeredAt = -Infinity;

  answered() {
    this.answeredAt = performance.now();
  }

  // possible is asked as the user begins to talk, of what they had seen then.
  possible(messages: readonly VoiceMessage[]) {
    return performance.now() - this.answeredAt < AGAIN_WITHIN_MS && !asksSomething(messages);
  }
}
