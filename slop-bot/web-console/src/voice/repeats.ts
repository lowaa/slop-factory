import { parseAnswer } from "./phrases";
import type { VoiceMessage } from "./voice_chat";

// Long enough to hear what the page made of an answer, such as the name of the
// chat it went to, and to wonder whether it was taken.
const AGAIN_WITHIN_MS = 15_000;

// Longer, as whoever still tries to choose may not know that the question is
// closed, and hardly anyone says "the second one" to an agent that asked nothing.
const CHOOSES_WITHIN_MS = 30_000;

// Not the one inside a link.
const asking = /[?？؟](?![\p{L}\p{N}])/u;

const lastSaid = (messages: readonly VoiceMessage[]) => messages.findLast(({ role }) => role !== "system");

// "Send" says yes to most of what the page asks.
export function isYesOrNo(text: string) {
  const is = parseAnswer(text)?.is;
  return is === "yes" || is === "no" || /^\W*send\W*$/i.test(text);
}

// Repeats tells when a "yes" or "no" may be the last answer said again, by
// someone who couldn't tell that the page had taken it. In the same way it tells
// when a choice is meant for the page, though nothing is being asked.
export class Repeats {
  private answeredAt = -Infinity;
  // When the user last asked for another chat, or the page stopped asking which,
  // if they have asked for nothing else since.
  private switchedAt = -Infinity;
  // What the agent last said before a prompt that the chat has taken.
  private repliedTo?: string;

  answered() {
    this.answeredAt = performance.now();
  }

  switched() {
    this.switchedAt = performance.now();
  }

  movedOn() {
    this.switchedAt = -Infinity;
  }

  // choosesChat reports whether "the second one" is about the switch that was
  // just asked for. unsettled: the page still looks for the chat or asks which.
  choosesChat(messages: readonly VoiceMessage[], unsettled: boolean) {
    if (this.switchedAt === -Infinity) return false;
    return unsettled || (performance.now() - this.switchedAt < CHOOSES_WITHIN_MS && !this.isAsked(messages));
  }

  // replied is for a prompt that the chat has taken. The page is told of it
  // among the messages only later.
  replied(prompt: string, messages: readonly VoiceMessage[]) {
    if (!messages.some(({ id }) => id === prompt)) this.repliedTo = lastSaid(messages)?.id;
  }

  // possible is asked as the user begins to talk, of what they had seen then.
  // replying: a prompt of theirs is on its way.
  possible(messages: readonly VoiceMessage[], replying: boolean) {
    return performance.now() - this.answeredAt < AGAIN_WITHIN_MS && (replying || !this.isAsked(messages));
  }

  // isAsked reports whether the agent waits for an answer. A question that the
  // user has said something to since has had its answer.
  isAsked(messages: readonly VoiceMessage[]) {
    const last = lastSaid(messages);
    return last?.role === "assistant" && last.id !== this.repliedTo && asking.test(last.text);
  }
}
