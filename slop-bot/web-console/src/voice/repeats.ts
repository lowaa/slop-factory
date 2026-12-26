import { parseAnswer } from "./phrases";
import type { VoiceMessage } from "./voice_chat";

// Long enough to hear what the page made of an answer, such as the name of the
// chat it went to, and to wonder whether it was taken.
const AGAIN_WITHIN_MS = 15_000;

// Not the one inside a link.
const asking = /[?？؟](?![\p{L}\p{N}])/u;

const lastSaid = (messages: readonly VoiceMessage[]) => messages.findLast(({ role }) => role !== "system");

export function isYesOrNo(text: string) {
  const is = parseAnswer(text)?.is;
  return is === "yes" || is === "no";
}

// Repeats tells when a "yes" or "no" may be the last answer said again, by
// someone who couldn't tell that the page had taken it.
export class Repeats {
  private answeredAt = -Infinity;
  // What the agent last said before a prompt that the chat has taken.
  private repliedTo?: string;

  answered() {
    this.answeredAt = performance.now();
  }

  // replied is for a prompt that the chat has taken. The page is told of it
  // among the messages only later.
  replied(prompt: string, messages: readonly VoiceMessage[]) {
    if (!messages.some(({ id }) => id === prompt)) this.repliedTo = lastSaid(messages)?.id;
  }

  // possible is asked as the user begins to talk, of what they had seen then.
  // replying: a prompt of theirs is on its way.
  possible(messages: readonly VoiceMessage[], replying: boolean) {
    return performance.now() - this.answeredAt < AGAIN_WITHIN_MS && (replying || !this.asked(messages));
  }

  // asked reports whether the agent waits for an answer. A question that the
  // user has said something to since has had its answer.
  private asked(messages: readonly VoiceMessage[]) {
    const last = lastSaid(messages);
    return last?.role === "assistant" && last.id !== this.repliedTo && asking.test(last.text);
  }
}
