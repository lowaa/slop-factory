import { isLabel, pressed } from "../buttons";
import { answerToCommand, isOfList } from "../command_question";
import { openQuestion } from "../desk";
import type { Stray } from "../held";
import { heldOrder, isDropping } from "../held_orders";
import { asksForHelp } from "../help";
import type { Question } from "../outbox";
import { answerToCancel, answerToWords, askAgain, buttonsOf, helpWith, hint, identityOf, isLikeAnOrder, mayAnswer, type Open } from "../questions";
import type { Words } from "../spoken_request";
import { inParts } from "../wording";
import { isJoined, isSameChat } from "./chat_region";
import type { Context, DeskCondition, DeskMoves, DeskRegion, Did, Effect, Event, Of, Reading } from "./desk_chart";
import { isHandsFree } from "./listening";
import { stops } from "./speech_region";
import { ignored } from "./statechart";

// The question that is open, and when it may be answered by an open microphone:
// only once it has been heard to its end. What began while it was being read may
// be the question's own words, heard through the microphone, and a "yes" among
// them would answer it. on_screen: it can't be answered aloud, or not yet. none:
// there is none. Whether to cancel the agent's turn comes before any other, which
// waits, and is asked from its start after that.

type State = "none" | "on_screen" | "wording" | "being_read" | "dying_away" | "open";
type Kind = "SELECT" | "ASKING" | "WORDED" | "NOT_SAID" | "HEARD_OUT" | "FADED" | "TALKED_OVER" | "ANSWER" | "ANSWER_DOUBTED";
type Moves<T extends Event["type"]> = DeskMoves<State, T>;
type When<T extends Event["type"]> = DeskCondition<T>;

type Asked = Pick<Context, "command" | "question" | "doubtfulCancel">;

// Why what was said may be no answer of the user's. own: it may be the page's own voice.
export type AnswerDoubt = Stray | "own";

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
  return { keep: { reading }, do: [{ do: "read_question", id, words, parts }] };
}

const asks = ({ command, doubtfulCancel }: Context, { question }: Of<"ASKING">) => openIn({ command, question, doubtfulCancel });
const isAloud = (context: Context, event: Of<"ASKING">) => !!asks(context, event)?.aloud;
const isAskedAnew = (context: Context, event: Of<"ASKING">) => event.anew || identityOf(asks(context, event)) !== context.put;

const put = (before: Effect[]) => (context: Context, event: Of<"ASKING">): Did => {
  const open = asks(context, event)!;
  const id = identityOf(open)!;
  return { keep: { question: event.question, put: id, missed: undefined }, do: [...before, { do: "put_question", id, visit: context.attempt, open }] };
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
    act: (context, { id, words }) => ({ keep: { reading: { ...readOut(context, id, words).keep.reading, stoppable: false } }, do: before }),
  },
  { to: "being_read", act: (context, { id, words, again }) => { const { keep, do: then } = readOut(context, id, words, again); return { keep, do: [...before, ...then] }; } },
];

// Its reading ends first. A reply that waits behind it is still to be heard.
const talkedOver: Moves<"TALKED_OVER"> = [
  {
    // It may have been answered on screen, or there is nobody to read it to.
    when: {
      name: "still asked, hands-free",
      holds: (context, { id, reading }, at) => isHandsFree(at) && at.link === "connected" && context.reading?.nth === reading && openId(context) === id,
    },
    act: ({ reading, attempt, playing }, { id }) => ({ do: [...stops(playing.filter(({ words }) => words.question === id)), { do: "read_again", id: reading!.id, visit: attempt, words: reading!.words }] }),
  },
  {},
];

export const settled: Did = { do: [{ do: "notice", text: "That was already settled, so what you said did nothing." }] };

const toCancel = (context: Context, { id, text, unclear }: Of<"ANSWER">) => !!context.doubtfulCancel && openId(context) === id && !!answerToCancel(text, unclear);
const toCommand = (context: Context, { id, text, unclear }: Of<"ANSWER">) => !!context.command && askedId(context) === id && !!answerToCommand(context.command, text, unclear);

// "Send that" may be about what is held as well, so then it sends neither.
const maySendHeld = ({ held }: Context, text: string) => { const order = heldOrder(text); return !!held.length && order?.do === "send" && !order.loose; };
const toWords = (context: Context, { id, text, unclear }: Of<"ANSWER">) => {
  const { command, question } = context;
  return !command && question && identityOf(question) === id && !maySendHeld(context, text) ? answerToWords(question, text, unclear) : undefined;
};
const says = (is: "yes" | "no" | "number"): When<"ANSWER"> => ({ name: is, holds: (context, event) => toWords(context, event)?.is === is });
const answered = (act: (question: Question, event: Of<"ANSWER">) => Effect[]) => ({ question }: Context, event: Of<"ANSWER">): Did => ({ do: [...act(question!, event), { do: "answered" }] });

const notice = (text: string): Effect => ({ do: "notice", text });
const notUnderstood = ({ text }: Of<"ANSWER">, then: string): Effect => notice((text ? `That sounded like “${text}”. ` : "No words were heard. ") + then);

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

// isOwnButton reports whether words are on a button of the question that is open, or
// mean its "no".
export function isOwnButton(context: Asked, text: string) {
  const open = openIn(context);
  return !!open && (!!pressed(buttonsOf(open), text) || isDropping(text));
}

// isOwnYes reports whether words are "yes" alone, or all that is on the button that
// agrees to it. If no button does, neither agrees to anything.
export function isOwnYes(context: Asked, text: string) {
  const open = openIn(context);
  const label = open && buttonsOf(open).yes;
  return !!label && (isLabel(label, text) || isLabel("Yes", text));
}

// Whoever isn't looking has to hear each time that they weren't understood. A
// television doesn't, and would have the page talk for ever. So what may be somebody
// else's is answered this often in a row, and after that only once it was quiet for
// a while.
const mostMissed = 3;
const LULL_MS = 30_000;

type Missed = Of<"ANSWER"> | Of<"ANSWER_DOUBTED">;

const missedBefore = ({ missed: before }: Context, id: string | undefined) => before?.id === id ? before : undefined;

function hasPatience(context: Context, at: number) {
  const before = missedBefore(context, openId(context));
  return !before || before.count < mostMissed || at - before.at >= LULL_MS;
}

// isForPage reports whether words were certainly said to the page.
function isForPage(open: Open, event: Missed) {
  if (event.held) return true;
  if (event.type === "ANSWER") return !event.echo && mayAnswer(open, event.text);
  return (event.why === "brief" || event.why === "stop") && mayAnswer(open, event.text);
}

// isNobodys reports whether nobody has to hear that words weren't understood.
function isNobodys(open: Open, event: Missed) {
  if (event.type === "ANSWER" || event.held) return false;
  return event.noise || ((event.why === "distant" || event.why === "made_up") && !mayAnswer(open, event.text));
}

const isTold = {
  name: "to be told aloud",
  holds: (context: Context, event: Missed) => {
    const open = openIn(context)!;
    return !isNobodys(open, event) && (isForPage(open, event) || hasPatience(context, event.at));
  },
};

// missed counts one more. It is not told aloud, but it wasn't quiet either.
function missed(context: Context, { at }: Missed) {
  const id = openId(context)!;
  const count = Math.min((missedBefore(context, id)?.count ?? 0) + 1, mostMissed);
  return { id, count, at };
}

// tell has the user hear what they can say, once it has done the rest. Help that they
// asked for starts the count again.
function tell(context: Context, event: Missed, does: Effect[], why?: string): Did {
  const open = openIn(context)!;
  const isHelp = asksForHelp(event.text);
  const now = missed(context, event);
  const waits = now.count === mostMissed && !isForPage(open, event);
  const { keep, do: then } = readOut(context, openId(context)!, isHelp ? helpWith(open) : askAgain(open, { said: event.text, why, waits }));
  return { keep: { ...keep, missed: isHelp && event.type === "ANSWER" ? undefined : now }, do: [...does, ...then] };
}

const answer = (...before: Effect[]): Moves<"ANSWER"> => [
  understood[0],
  {
    // Whatever it is that they lost track of, only what is open can be answered.
    when: { name: "a call for help", holds: (_, { text }) => asksForHelp(text) }, to: "being_read",
    act: (context, event) => tell(context, event, [...before, notice(hint(openIn(context)!))]),
  },
  ...understood.slice(1),
  { when: { name: "to what waits, and not understood", holds: (context, { id }) => isWaiting(context, id) }, act: (_, event) => ({ do: [notUnderstood(event, "You’ll be asked again.")] }) },
  { when: isTold, to: "being_read", act: (context, event) => tell(context, event, [...before, noAnswer(context, event)], isUnclear(context, event) ? unclear.said : undefined) },
  { act: (context, event) => ({ keep: { missed: missed(context, event) }, do: [noAnswer(context, event)] }) },
];

const notAnAnswer: Record<AnswerDoubt, { shown: string; said: string }> = {
  distant: { shown: "That was much quieter than you usually are, so it didn’t answer the question. Say it again, or answer on screen.", said: "That was much quieter than you usually are." },
  brief: { shown: "That was too short to be sure of, so it didn’t answer the question. Say it again, or answer on screen.", said: "That was too short to be sure of." },
  made_up: { shown: "That didn’t sound like an answer, so nothing was done. Say it again, or answer on screen.", said: "That didn’t sound like an answer." },
  stop: { shown: "That may have been “Stop”, so it didn’t answer the question. Say “no”, or answer on screen.", said: "I’m not sure what that was." },
  own: { shown: "That may have been this page’s own words, so it didn’t count. Say “yes” to agree, or answer on screen.", said: "That may have been my own voice." },
};

const unclear = { shown: "That wasn’t clear enough to be sure of, so it didn’t answer the question. Say it again, or answer on screen.", said: "That wasn’t clear enough to be sure of." };
// isUnclear reports whether words were an answer, had they been clear. Over the list
// they are said back instead, as they may be any chat's name.
const isUnclear = ({ command, ...others }: Context, { text, unclear: is }: Of<"ANSWER">) =>
  is && !isOfList(command) && mayAnswer(openIn({ command, ...others })!, text);
const noAnswer = (context: Context, event: Of<"ANSWER">) => isUnclear(context, event) ? notice(unclear.shown) : notUnderstood(event, hint(openIn(context)!));

const toldOnScreen = (_: Context, { why }: Of<"ANSWER_DOUBTED">): Did => ({ do: [notice(notAnAnswer[why].shown)] });

const doubted = (...before: Effect[]): Moves<"ANSWER_DOUBTED"> => [
  { when: { name: "not to what is open", holds: (context, { id }) => openId(context) !== id }, act: toldOnScreen },
  { when: isTold, to: "being_read", act: (context, event) => tell(context, event, [...before, notice(notAnAnswer[event.why].shown)], notAnAnswer[event.why].said) },
  { act: (context, event) => ({ keep: { missed: missed(context, event) }, ...toldOnScreen(context, event) }) },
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
      ANSWER: [{ act: () => settled }], ANSWER_DOUBTED: [{ act: toldOnScreen }],
    },
    // Nothing of it is being read, or will be until it is put again.
    on_screen: { SELECT: ignored, ASKING: asking(), WORDED: worded(), ...silent, TALKED_OVER: ignored, ANSWER: answer(), ANSWER_DOUBTED: doubted() },
    // It is about to be read as it is.
    wording: { SELECT: ignored, ASKING: asking(), WORDED: worded(), ...silent, TALKED_OVER: ignored, ANSWER: answer(), ANSWER_DOUBTED: doubted() },
    being_read: {
      SELECT: leaves(), ASKING: asking(), WORDED: worded(), FADED: ignored, TALKED_OVER: talkedOver, ANSWER: answer(), ANSWER_DOUBTED: doubted(),
      NOT_SAID: [{ when: isRead }, { to: "open" }],
      HEARD_OUT: [
        { when: isRead },
        { when: { name: "more to come", holds: ({ reading }) => reading!.left > 1 }, act: ({ reading }) => ({ keep: { reading: { ...reading!, left: reading!.left - 1 } } }) },
        // The device can still be sounding the end of it.
        { when: { name: "it still sounds", holds: (_, { sounds }) => sounds }, to: "dying_away", act: () => ({ do: [{ do: "start_timer", timer: "dying_away" }] }) },
        { to: "open" },
      ],
    },
    dying_away: {
      SELECT: leaves(stop), ASKING: asking({ before: [stop] }), WORDED: worded(stop), NOT_SAID: ignored, HEARD_OUT: ignored, TALKED_OVER: talkedOver, ANSWER: answer(stop), ANSWER_DOUBTED: doubted(stop),
      FADED: [{ to: "open" }],
    },
    // What was said over its reading came to nothing, and it was heard to its end.
    open: { SELECT: ignored, ASKING: asking(), WORDED: worded(), ...silent, TALKED_OVER: ignored, ANSWER: answer(), ANSWER_DOUBTED: doubted() },
  },
};
