import { answerToCommand, isOfList } from "../command_question";
import { openQuestion } from "../desk";
import type { Question } from "../outbox";
import { answerToCancel, answerToWords, askAgain, hint, identityOf, isChoosing, isLikeAnOrder, type Open } from "../questions";
import type { Words } from "../spoken_request";
import { inParts } from "../wording";
import { isJoined, isSameChat } from "./chat_region";
import type { Context, DeskCondition, DeskMoves, DeskRegion, Did, Effect, Event, Of, Reading } from "./desk_chart";
import { isHandsFree } from "./listening";
import { ignored } from "./statechart";

// The question that is open, and when it may be answered by an open microphone:
// only once it has been heard to its end. What began while it was being read may
// be the question's own words, heard through the microphone, and a "yes" among
// them would answer it. on_screen: it can't be answered aloud, or not yet. none:
// there is none. Whether to cancel the agent's turn comes before any other, which
// waits, and is asked from its start after that.

type State = "none" | "on_screen" | "wording" | "being_read" | "dying_away" | "open";
type Kind = "SELECT" | "ASKING" | "WORDED" | "NOT_SAID" | "HEARD_OUT" | "FADED" | "TALKED_OVER" | "ANSWER";
type Moves<T extends Event["type"]> = DeskMoves<State, T>;
type When<T extends Event["type"]> = DeskCondition<T>;

const tune: Effect = { do: "tune" };

type Asked = Pick<Context, "command" | "question" | "doubtfulCancel">;

const openIn = ({ command, question, doubtfulCancel }: Asked): Open | undefined => openQuestion({ command, question, doubtfulCancel });
export const openId = (context: Asked) => identityOf(openIn(context));

// askedId is that of the one that waits for whether to cancel, if any does. The user
// may have heard it, and begun to answer, before that was asked.
export const askedId = ({ command, question }: Asked) => openId({ command, question });
export const isAsked = (context: Asked, id: string) => openId(context) === id || askedId(context) === id;
const isWaiting = (context: Asked, id: string) => openId(context) !== id && askedId(context) === id;

// readOut has a question said. again: it was cut short by what was no order,
// perhaps its own echo, so that this time nothing is to cut it short.
function readOut({ reading: last }: Context, id: string, words: Words, again = false): { keep: { reading: Reading }; do: Effect[] } {
  const parts = inParts(words.text);
  const reading = { id, words, nth: (last?.nth ?? 0) + 1, left: parts.length, stoppable: !again && !isLikeAnOrder(words.text) };
  return { keep: { reading }, do: [{ do: "read_question", id, words, parts }, tune] };
}

// The microphone listens for the answer from now on.
const mayBeAnswered = (...before: Effect[]): Effect[] => [...before, tune];
const heard = { to: "open", act: (): Did => ({ do: mayBeAnswered() }) } as const;

const asks = ({ command, doubtfulCancel }: Context, { question }: Of<"ASKING">) => openIn({ command, question, doubtfulCancel });
const isAloud = (context: Context, event: Of<"ASKING">) => !!asks(context, event)?.aloud;
const isAskedAnew = (context: Context, event: Of<"ASKING">) => event.anew || identityOf(asks(context, event)) !== context.put;

const put = (before: Effect[]) => (context: Context, event: Of<"ASKING">): Did => {
  const open = asks(context, event)!;
  const id = identityOf(open)!;
  return { keep: { question: event.question, put: id }, do: [...before, { do: "put_question", id, visit: context.attempt, open }] };
};

// before: what has to end first, by the state that is left. to: where the same
// question is, if not there. Until the chat is open its name comes first.
const asking = ({ before = [], to }: { before?: Effect[]; to?: State } = {}): Moves<"ASKING"> => {
  const keep = (_: Context, { question }: Of<"ASKING">): Did => ({ keep: { question }, do: before });
  return [
    { when: { name: "a question, but no chat yet", holds: (context, event, at) => !isJoined(at) && !!asks(context, event) }, to: "on_screen", act: keep },
    { when: { name: "no chat yet", holds: (_context, _event, at) => !isJoined(at) }, to: "none", act: keep },
    { when: { name: "nothing", holds: (context, event) => !asks(context, event) }, to: "none", act: (_, { question }) => ({ keep: { question, put: undefined }, do: before }) },
    { when: { name: "something else, aloud", holds: (context, event) => isAskedAnew(context, event) && isAloud(context, event) }, to: "wording", act: put(before) },
    { when: { name: "something else", holds: isAskedAnew }, to: "on_screen", act: put(before) },
    { when: { name: "the same, on screen alone", holds: (context, event) => !isAloud(context, event) }, to: "on_screen", act: keep },
    { to, act: (_, { question }) => ({ keep: { question } }) },
  ];
};

// Whoever leaves a chat leaves the reading of its question. One that goes along is
// put to them anew, after the next chat's name.
const leaves = (...before: Effect[]): Moves<"SELECT"> => [
  { when: isSameChat },
  { to: "on_screen", act: () => ({ do: before }) },
];

const isStale: When<"WORDED"> = { name: "no longer asked", holds: ({ put: last, attempt }, { id, visit, again }) => visit !== attempt || (!again && id !== last) };
const worded = (...before: Effect[]): Moves<"WORDED"> => [
  { when: isStale },
  // There is nothing to mistake for an answer.
  {
    when: { name: "not to be read out", holds: (_, { silent }) => silent }, to: "open",
    act: (context, { id, words }) => ({ keep: { reading: { ...readOut(context, id, words).keep.reading, stoppable: false } }, do: mayBeAnswered(...before) }),
  },
  { to: "being_read", act: (context, { id, words, again }) => { const { keep, do: then } = readOut(context, id, words, again); return { keep, do: [...before, ...then] }; } },
];

// Its reading ends first, with the microphone as it was for that.
const talkedOver: Moves<"TALKED_OVER"> = [
  {
    // It may have been answered on screen, or there is nobody to read it to.
    when: {
      name: "still asked, hands-free",
      holds: (context, { id, reading }, at) => isHandsFree(at) && at.link === "connected" && context.reading?.nth === reading && openId(context) === id,
    },
    act: ({ reading, attempt }) => ({ do: [{ do: "stop_speaking" }, { do: "read_again", id: reading!.id, visit: attempt, words: reading!.words }] }),
  },
  {},
];

export const settled: Did = { do: [{ do: "notice", text: "That was already settled, so what you said did nothing." }] };

const toCancel = (context: Context, { id, text, unclear }: Of<"ANSWER">) => !!context.doubtfulCancel && openId(context) === id && !!answerToCancel(text, unclear);
const toCommand = (context: Context, { id, text, unclear }: Of<"ANSWER">) => !!context.command && askedId(context) === id && !!answerToCommand(context.command, text, unclear);
const toWords = ({ command, question }: Context, { id, text, unclear }: Of<"ANSWER">) => !command && question && identityOf(question) === id ? answerToWords(question, text, unclear) : undefined;
const says = (is: "yes" | "no" | "number"): When<"ANSWER"> => ({ name: is, holds: (context, event) => toWords(context, event)?.is === is });
const answered = (act: (question: Question, event: Of<"ANSWER">) => Effect[]) => ({ question }: Context, event: Of<"ANSWER">): Did => ({ do: [...act(question!, event), { do: "answered" }] });

const notUnderstood = ({ text }: Of<"ANSWER">, then: string): Effect =>
  ({ do: "notice", text: (text ? `That sounded like “${text}”. ` : "No words were heard. ") + then });

const understood: Moves<"ANSWER"> = [
  { when: { name: "settled already", holds: (context, { id }) => !isAsked(context, id) }, act: () => settled },
  { when: { name: "an answer to whether to cancel", holds: toCancel } },
  { when: { name: "an answer to a command", holds: toCommand } },
  { when: says("no"), act: answered(({ key }) => [{ do: "discard_words", key }, { do: "notice", text: "Discarded. Nothing was sent." }]) },
  { when: says("yes"), act: answered(({ key, text }) => [{ do: "answer_words", key, text }]) },
  {
    when: says("number"),
    act: (context, event) => {
      const number = toWords(context, event);
      return answered(({ key }) => number?.is === "number" ? [{ do: "correct_words", key, id: number.id }] : [])(context, event);
    },
  },
];

const answer = (...before: Effect[]): Moves<"ANSWER"> => [
  ...understood,
  { when: { name: "to what waits, and not understood", holds: (context, { id }) => isWaiting(context, id) }, act: (_, event) => ({ do: [notUnderstood(event, "You’ll be asked again.")] }) },
  {
    // There is more than one way to say which chat, so whoever isn't looking has
    // to hear each time that theirs wasn't understood. Over the list any name will
    // do, so what is said to somebody else would have it ask for ever.
    when: { name: "not understood, the first time or of several chats", holds: (context, { id }) => context.unclear !== id || (isChoosing(openIn(context)!) && !isOfList(context.command)) },
    to: "being_read",
    act: (context, event) => {
      const { keep, do: then } = readOut(context, event.id, { text: askAgain(openIn(context)!, event.text), source: "announcement" });
      return { keep: { ...keep, unclear: event.id }, do: [...before, notUnderstood(event, hint(openIn(context)!)), ...then] };
    },
  },
  { act: (context, event) => ({ do: [notUnderstood(event, hint(openIn(context)!))] }) },
];

const isRead = { name: "another question", holds: ({ reading }: Context, { id }: { id: string }) => reading?.id !== id };
const stop: Effect = { do: "stop_timer", timer: "dying_away" };
const silent = { NOT_SAID: ignored, HEARD_OUT: ignored, FADED: ignored } as const;

export const question: DeskRegion<State, Kind> = {
  starts: "none",
  states: {
    none: {
      // Its chat is open again, but not its name said yet.
      SELECT: ignored, ASKING: asking({ to: "on_screen" }), WORDED: ignored, ...silent, TALKED_OVER: ignored,
      ANSWER: [{ act: () => settled }],
    },
    // Nothing of it is being read, or will be until it is put again.
    on_screen: { SELECT: ignored, ASKING: asking(), WORDED: worded(), ...silent, TALKED_OVER: ignored, ANSWER: answer() },
    // It is about to be read as it is.
    wording: { SELECT: ignored, ASKING: asking(), WORDED: worded(), ...silent, TALKED_OVER: ignored, ANSWER: answer() },
    being_read: {
      SELECT: leaves(), ASKING: asking(), WORDED: worded(), FADED: ignored, TALKED_OVER: talkedOver, ANSWER: answer(),
      NOT_SAID: [{ when: isRead }, { to: "open" }],
      HEARD_OUT: [
        { when: isRead },
        { when: { name: "more to come", holds: ({ reading }) => reading!.left > 1 }, act: ({ reading }) => ({ keep: { reading: { ...reading!, left: reading!.left - 1 } } }) },
        // The device can still be sounding the end of it.
        { when: { name: "it still sounds", holds: (_, { sounds }) => sounds }, to: "dying_away", act: () => ({ do: [{ do: "start_timer", timer: "dying_away" }] }) },
        heard,
      ],
    },
    dying_away: {
      SELECT: leaves(stop), ASKING: asking({ before: [stop] }), WORDED: worded(stop), NOT_SAID: ignored, HEARD_OUT: ignored, TALKED_OVER: talkedOver, ANSWER: answer(stop),
      FADED: [heard],
    },
    // What was said over its reading came to nothing, and it was heard to its end.
    open: { SELECT: ignored, ASKING: asking(), WORDED: worded(), ...silent, TALKED_OVER: ignored, ANSWER: answer() },
  },
};
