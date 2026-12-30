import { picks } from "../command_question";
import { isNoise, strayIn } from "../held";
import { orderIn, type HeldOrder } from "../held_orders";
import { asksForHelp } from "../help";
import type { CancelDoubt } from "../desk";
import type { Utterance } from "../outbox";
import { isNaming, isOnlyChoice, mayGoOn, parseCommand } from "../phrases";
import { isYesOrNo } from "../repeats";
import { mayBeStop, mayCancel, spokenOrder } from "../spoken_order";
import { inWholes, type SpokenRequest } from "../spoken_request";
import { owing } from "./command_region";
import type { Context, DeskCondition, DeskMoves, DeskRegion, Did, Effect, Event, Of } from "./desk_chart";
import { dismissalIn } from "./held_region";
import { isHandsFree } from "./listening";
import { isAsked, isOwnButton, isOwnYes, settled, type AnswerDoubt } from "./question_region";
import type { Said } from "./microphone_region";
import { onScreen } from "./speech_region";
import { ignored, type Move } from "./statechart";

// What the user asks hands-free, until they hear something back. A pause may have
// ended a turn in the middle of it, so what they say next is more of the same.
// may_go_on: what they said may be only the start of a command. said: all of it was
// dealt with, as far as it came to anything.
//
// It is also where an utterance goes once it is written down, whoever it is for.

type State = "nothing_asked" | "being_said" | "may_go_on" | "said";
type Kind = "WRITTEN" | "GOES_ON" | "UNSENT" | "WENT_ON" | "TAKEN_UP" | "NO_MORE" | "SENT_ANYWAY" | "ASKED_ABOUT" | "ALOUD" | "GONE_ELSEWHERE";
type Moves<T extends Event["type"]> = DeskMoves<State, T>;
type When<T extends Event["type"]> = DeskCondition<T>;
type Act<T extends Event["type"]> = (context: Context, event: Of<T>) => Did;

// Rest is what waits a moment for the rest of it. order: about what is held.
interface Rest {
  words: Utterance;
  why: "stop" | "order" | "command";
  // The turn that was running as it was said.
  turn?: string;
  // It may be about something else after all.
  unsure?: boolean;
}

export interface Asked {
  request: SpokenRequest;
  // How many of its utterances haven't come to words yet.
  saying: number;
  // What was said of it so far, and is yet to be dealt with.
  parts: readonly Utterance[];
  rest?: Rest;
  // A question about it is on its way and hasn't been heard, so the user may
  // still go on. That can be while they do.
  asking: boolean;
}

export interface Requests {
  asked?: Asked;
  // Those that the user has heard something back on, or left, while some of it
  // was still to be written down or might have gone on.
  earlier: readonly Asked[];
}

export const nothingAsked: Requests = { earlier: [] };

const notice = (text: string): Effect => ({ do: "notice", text });
// The words are nowhere else, so this is all that the user gets to know of them.
const nothingDone = (text: string): Effect => ({ do: "notice", text, too: true });

const isOver = ({ saying, parts, rest }: Asked) => !saying && !parts.length && !rest;
const find = ({ asked, earlier }: Requests, request: SpokenRequest) => [...(asked ? [asked] : []), ...earlier].find(one => one.request === request);

// changed has one request be otherwise, whether it is still the one that is asked
// or not. One that is not is forgotten once it is over.
function changed({ asked, earlier }: Requests, request: SpokenRequest, change: (one: Asked) => Partial<Asked>): Requests {
  const before = find({ asked, earlier }, request) ?? { request, saying: 0, parts: [], asking: false };
  const after = { ...before, ...change(before) };
  if (asked?.request === request) return { asked: after, earlier };
  return { asked, earlier: [...earlier.filter(one => one.request !== request), ...(isOver(after) ? [] : [after])] };
}

// done is the user asking nothing any more. What was still held back is left on
// screen, as nothing would have it said later.
function done(context: Context) {
  const { asked, earlier } = context;
  const { keep, do: effects } = onScreen(context);
  return { keep: { ...keep, asked: undefined, earlier: asked && !isOver(asked) ? [...earlier, asked] : earlier }, do: effects };
}

function stateOf({ asked }: Requests): State {
  if (!asked) return "nothing_asked";
  if (asked.saying) return "being_said";
  return asked.rest ? "may_go_on" : "said";
}

const leftWith: Record<State, string> = {
  nothing_asked: "nothing is asked then", being_said: "more is being said then", may_go_on: "it may go on then", said: "all of it is said then",
};

// leads has a move lead to where the request then belongs, of the states that it
// can.
function leads<T extends Event["type"]>({ when, act }: { when?: When<T>; act: Act<T> }, ...to: readonly State[]): Moves<T> {
  const belongs = (context: Context, event: Of<T>) => stateOf({ ...context, ...act(context, event).keep });
  const last = to.at(-1)!;
  return [
    ...to.slice(0, -1).map(state => ({
      to: state, act,
      when: {
        name: when ? `${when.name}, and ${leftWith[state]}` : leftWith[state],
        holds: (context: Context, event: Of<T>, at: Readonly<Record<string, string>>) => (!when || when.holds(context, event, at)) && belongs(context, event) === state,
      },
    })),
    { to: last, when, act },
  ];
}

// While a question is read, its own words may be all that is heard. So nothing
// counts but an order to stop, which is a "no": a yes sends what the question reads
// out, and has to come after all of it.
const over = ({ said }: Of<"WRITTEN">) => said.over;
const stops = ({ words, stray }: Of<"WRITTEN">) => spokenOrder(words.text) === "quiet" && stray !== "distant";
const isStillOpen = (context: Context, { id }: { id: string }) => isAsked(context, id);

// toldOver is what the user hears of words that count for nothing. Once the question
// is gone they may be all that was heard of it, and then nobody said anything.
function toldOver(context: Context, { said, words: { text }, own }: Of<"WRITTEN">) {
  if (!text) return [];
  if (isStillOpen(context, said.over!)) return [notice("Only “stop” or “cancel” counts while a question is read. Answer once it has been.")];
  return own ? [] : [nothingDone(`You said “${text}” while a question was read, so it wasn’t sent.`)];
}

const overQuestion: Moves<"WRITTEN"> = [
  {
    when: { name: "stop, over a question", holds: (context, event) => !!over(event) && stops(event) && isStillOpen(context, over(event)!) },
    act: (_, event) => ({ do: [{ do: "stop_speaking" }, { do: "give_answer", id: over(event)!.id, text: "No.", doubts: [], held: false, echo: false }] }),
  },
  { when: { name: "stop, over a question that is gone", holds: (_, event) => !!over(event) && stops(event) }, act: () => settled },
  {
    when: { name: "something else over a question", holds: (_, event) => !!over(event) },
    act: (context, event) => ({ do: [{ do: "talked_over", over: over(event)! }, ...toldOver(context, event)] }),
  },
];

const wasHandsFree = ({ words }: Of<"WRITTEN">) => words.spoken?.input === "hands_free";
// One that is only brief may still be the end of a request, or an order, but no answer,
// unless isBriefAnswer knows it for one.
const strayAnswer = (event: Of<"WRITTEN">) => event.stray ?? (wasHandsFree(event) ? strayIn(event.words.doubts) : undefined);

// isBriefAnswer reports whether words are enough of an answer though they are brief.
// Most names are short, and to go to a chat that is on offer harms nothing. Slop Voice
// lets "yes" and the like through, but doesn't know which words this question has on
// its buttons.
const isBriefAnswer = (context: Context, { words: { text, enough } }: Of<"WRITTEN">) =>
  picks(context.command, text) || (!!enough && isOwnButton(context, text));

// stillDoubted is what is in doubt of an answer. An unclear yes is none, as what it
// does can't be taken back. But "yes" alone and the very word that is on the button are
// expected, so it takes less to be sure of them, unless it may be the page's own voice.
const stillDoubted = (context: Context, { words: { text, doubts, sure }, echo }: Of<"WRITTEN">) =>
  sure && !echo && isOwnYes(context, text) ? doubts.filter(({ reason }) => reason !== "unclear") : doubts;

const doubt = (event: Of<"WRITTEN">, why: AnswerDoubt): Did => {
  const { said, words: { text } } = event;
  return { do: [{ do: "doubt_answer", id: said.answers!, text, why, noise: isNoise(text), held: !wasHandsFree(event) }] };
};
const give = (context: Context, event: Of<"WRITTEN">): Did => {
  const { said, words: { text }, echo } = event;
  return { do: [{ do: "give_answer", id: said.answers!, text, doubts: stillDoubted(context, event), held: !wasHandsFree(event), echo: !!echo }] };
};

const answers: Moves<"WRITTEN"> = [
  // A question's last words may be a yes themselves, as in "Send it?", and what a
  // yes sends can't be taken back.
  { when: { name: "the question’s own yes", holds: (_, { said, own }) => !!said.answers && own }, act: (_, event) => doubt(event, "own") },
  // An open microphone takes a cough for speech now and then.
  { when: { name: "no answer in it", holds: (_, event) => !!event.said.answers && wasHandsFree(event) && !event.words.text } },
  // It harms nothing, and "help" alone is nearly always brief.
  { when: { name: "a call for help", holds: (_, event) => !!event.said.answers && asksForHelp(event.words.text) && (strayAnswer(event) ?? "brief") === "brief" }, act: give },
  {
    when: {
      name: "an answer that may not be the user’s",
      holds: (context, event) => {
        const stray = strayAnswer(event);
        return !!event.said.answers && !!stray && !(stray === "brief" && isBriefAnswer(context, event));
      },
    },
    act: (_, event) => doubt(event, strayAnswer(event)!),
  },
  {
    when: { name: "about what is held, whatever is asked", holds: (context, { said, words: { text } }) => !!said.answers && !!dismissalIn(context, { id: said.answers, text }) },
    act: (context, { said, words: { text } }) => ({ do: [dismissalIn(context, { id: said.answers!, text })!] }),
  },
  {
    when: { name: "an answer", holds: (_, { said }) => !!said.answers },
    act: give,
  },
];

type Spoken = Pick<Of<"SENT_ANYWAY">, "said" | "words"> & Pick<Of<"WRITTEN">, "echo">;

// cancelDoubt is why the user may not have meant to end that turn. Only the short words
// can be about anything else.
function cancelDoubt({ said, words: { text, doubts }, echo }: { said: Spoken["said"] & Pick<Said, "recent" | "own">; words: Utterance; echo?: boolean }): CancelDoubt | undefined {
  if (doubts.length) return "misheard";
  if (said.recent) return "just_began";
  if (echo) return "echo";
  return said.own && spokenOrder(text) !== "cancel" ? "other" : undefined;
}

// endsTurn reports whether words end the turn that ran as they began. With none, the
// short ones are for whatever else there is to end.
const endsTurn = ({ said, words: { text } }: Spoken) => !!said.turn && mayCancel(text);

// orders is what a whole utterance means to the page itself. then: what else is to
// be done after it.
function orders<E extends Spoken>(then: (event: E) => Effect[]): Move<State, Context, E, Effect>[] {
  const is = (order: ReturnType<typeof spokenOrder>) => (_: Context, { words }: Spoken) => !!words.text && spokenOrder(words.text) === order;
  const latest = ({ told, visit }: Context, { said }: Spoken) => said.chat.id === visit?.id ? told.at(-1) : undefined;
  return [
    { when: { name: "no words, by an open microphone", holds: (_, { words }, at) => !words.text && isHandsFree(at) }, act: (_, event) => ({ do: then(event) }) },
    { when: { name: "no words", holds: (_, { words }) => !words.text }, act: (_, event) => ({ do: [notice("No words were heard, so nothing was sent. Try again."), ...then(event)] }) },
    {
      when: { name: "cancel", holds: (context, event) => is("cancel")(context, event) || endsTurn(event) },
      act: (_, event) => ({ do: [{ do: "cancel_spoken", said: event.said, why: cancelDoubt(event) }, ...then(event)] }),
    },
    {
      when: { name: "quiet", holds: is("quiet") },
      act: (_, event) => ({
        do: [
          { do: "stop_speaking" },
          notice(event.said.turn ? "The agent is still working. To stop that, say “cancel” or use Cancel turn." : "Nothing was sent."),
          ...then(event),
        ],
      }),
    },
    {
      when: { name: "more detail on what was read last", holds: (context, event) => is("detail")(context, event) && !!latest(context, event) },
      act: (context, event) => ({ do: [{ do: "read_more", message: latest(context, event)! }, ...then(event)] }),
    },
  ];
}

// isForOther reports whether an order that ends things was for something else.
const isForOther = ({ ends }: Pick<HeldOrder, "ends">, said: Said) => !!ends && said.ends !== "nothing" && said.ends !== "maybe";

const wentOn = ({ said }: Of<"WRITTEN">, words?: Utterance): Effect => ({ do: "went_on", said, words });

// written is what an utterance is for, now that its words are known.
const written: Moves<"WRITTEN"> = [
  ...overQuestion,
  ...answers,
  { when: { name: "the page’s own voice", holds: (_, { own }) => own }, act: (_, event) => ({ do: [wentOn(event)] }) },
  {
    when: { name: "not the user’s to act on", holds: (_, { stray }) => !!stray },
    act: (_, event) => ({
      do: [{ do: "hold", words: { ...event.words, request: event.said.request }, why: event.stray!, turn: event.said.turn, level: event.level }, wentOn(event)],
    }),
  },
  {
    // Otherwise it only silences the page.
    when: { name: "cancel, with only what is held to end", holds: (_, { said, words }) => { const order = orderIn(words); return !!order?.ends && !endsTurn({ said, words }) && !isForOther(order, said); } },
    act: (_, event) => ({ do: [wentOn(event, event.words)] }),
  },
  ...orders<Of<"WRITTEN">>(event => [wentOn(event)]),
  { when: { name: "by the button", holds: (_, { said }) => !said.request }, act: (_, { words }) => ({ do: [{ do: "obey", words, read: false }] }) },
  { act: (_, event) => ({ do: [wentOn(event, event.words)] }) },
];

// What the user meant to be sent after all is still what it is to the page.
const sentAnyway: Moves<"SENT_ANYWAY"> = [
  ...orders<Of<"SENT_ANYWAY">>(() => []),
  {
    // Once the user has heard something back, it isn't more of what they asked.
    act: ({ asked }, { words }) => ({
      do: [{ do: "obey", words: { ...words, request: words.request === asked?.request ? words.request : undefined }, read: true }],
    }),
  },
];

// What of it can still be held back is taken back, and what waited for more has it.
const goesOn: Moves<"GOES_ON"> = [{
  to: "being_said",
  act: ({ asked, earlier }, { request }) => {
    const before: Omit<Asked, "asking"> = asked?.request === request ? asked : { request, saying: 0, parts: [] };
    const { rest } = before;
    return {
      keep: { asked: { request, saying: before.saying + 1, parts: [...(rest ? [rest.words] : []), ...before.parts], asking: false }, earlier },
      do: [...(rest ? [{ do: "stop_waiting" as const, request }] : []), { do: "take_back", request }],
    };
  },
}];

// It was said before anything that is still to be dealt with. It comes as the user
// goes on, before anything else can happen.
const unsent: Moves<"UNSENT"> = [{ act: (context, { request, words }) => ({ keep: changed(context, request, ({ parts }) => ({ parts: [...words, ...parts] })) }) }];

// Once nothing more of it is being said, the page goes on with all of it.
const went: Act<"WENT_ON"> = (context, { said, words }) => {
  const { request } = said;
  const before = find(context, request!);
  const saying = Math.max(0, (before?.saying ?? 0) - 1);
  const parts = [...before?.parts ?? [], ...(words ? [words] : [])];
  if (saying) return { keep: changed(context, request!, () => ({ saying, parts })) };
  const all = inWholes(parts);
  return {
    keep: changed(context, request!, () => ({ saying, parts: [] })),
    do: [
      ...all.map((whole, at): Effect => ({ do: "take_up", words: { ...whole, request }, said, last: at === all.length - 1 })),
      { do: "say_held" },
    ],
  };
};

const noRequest: Move<State, Context, Of<"WENT_ON">, Effect> = { when: { name: "no part of a request", holds: (_, { said }) => !said.request } };

// Only one thing waits at a time. The user didn't go on with what already did, so
// that is dealt with first.
const waits = (why: Rest["why"], ...before: Effect[]): Act<"TAKEN_UP"> => (context, { words, said: { turn, ends } }) => {
  const request = words.request!;
  const waited = find(context, request)?.rest;
  return {
    keep: changed(context, request, () => ({ rest: { words, why, turn, unsure: why === "order" && !!orderIn(words)?.ends && ends === "maybe" } })),
    do: [...before, ...(waited ? [overdue(waited)] : []), { do: "wait_for_more", request }],
  };
};

// About what is held, unless it is an answer that somebody has just asked for.
const isAboutHeld: When<"TAKEN_UP"> = {
  name: "about what is held",
  holds: (_, { words, said, asked }) => {
    const order = orderIn(words);
    return !!order && !(order.loose && (asked || (order.loose !== "asked" && !!said.repeats))) && !isForOther(order, said);
  },
};
const holds = (why: "repeated" | "choice" | undefined): Act<"TAKEN_UP"> => (_, { words, said: { turn } }) =>
  ({ do: [{ do: "hold", words, why: why ?? strayIn(words.doubts)!, turn }] });

// takenUp is what a whole of a request comes to: all of it that belongs together.
const takenUp = (...to: State[]): Moves<"TAKEN_UP"> => {
  // The request can be an earlier one, which doesn't change where this one is.
  const waiting = (when: When<"TAKEN_UP">, act: Act<"TAKEN_UP">): Moves<"TAKEN_UP"> => to.length ? leads({ when, act }, "may_go_on", ...to) : [{ when, act }];
  return [
    // Silent at once, in case it was. If the user goes on after all, "start" was the
    // beginning of what they ask.
    ...waiting({ name: "maybe stop", holds: (_, { words }) => mayBeStop(words.text, true) }, waits("stop", { do: "stop_speaking" })),
    ...waiting(isAboutHeld, waits("order")),
    {
      when: { name: "brief", holds: (_, { words }) => strayIn(words.doubts) === "brief" },
      act: (_, { words, said: { turn } }) => ({ do: [{ do: "name_or_hold", words, turn }] }),
    },
    { when: { name: "made up", holds: (_, { words }) => !!strayIn(words.doubts) }, act: holds(undefined) },
    { when: { name: "the last answer again", holds: (_, { words, said }) => !!said.repeats && isYesOrNo(words.text) }, act: (context, event) => ({ do: [{ do: "answered" }, ...holds("repeated")(context, event).do!] }) },
    { when: { name: "a choice for the page, which asks none", holds: (_, { words, choosing }) => choosing && isOnlyChoice(words.text) }, act: holds("choice") },
    // Half of a command is neither carried out nor sent.
    ...waiting({ name: "maybe half a command", holds: (_, { words, last }) => last && mayGoOn(words.text) }, waits("command")),
    { act: (_, { words }) => ({ do: [{ do: "obey", words, read: false }] }) },
  ];
};

function overdue({ words, why, turn, unsure }: Rest): Effect {
  if (why === "stop") return { do: "hold", words, why, turn };
  if (why === "order") return { do: "obey_about_held", words, unsure: !!unsure };
  if (parseCommand(words.text)) return { do: "obey", words, read: false };
  return nothingDone(`“${words.text}” sounded unfinished, so nothing was done. Say all of it again.`);
}

const noMore: Act<"NO_MORE"> = (context, { request }) => {
  const rest = find(context, request)?.rest;
  return rest ? { keep: changed(context, request, () => ({ rest: undefined })), do: [overdue(rest)] } : {};
};

const another = <T extends Event["type"]>(whose: (event: Of<T>) => SpokenRequest | undefined): Move<State, Context, Of<T>, Effect> =>
  ({ when: { name: "another request", holds: ({ asked }, event) => whose(event) !== asked?.request } });

const askedAbout: Moves<"ASKED_ABOUT"> = [
  another(({ request }) => request),
  {
    when: { name: "to be heard", holds: ({ question }, { quiet }, at) => !!question?.aloud && !quiet && isHandsFree(at) && at.link === "connected" },
    act: (context, { request }) => ({ keep: changed(context, request, () => ({ asking: true })) }),
  },
  { act: (context, { request }) => ({ keep: changed(context, request, () => ({ asking: false })) }) },
];

// Hearing something back, what the user says next is something new. Hearing a
// question, they have to answer it first.
const aloud: Moves<"ALOUD"> = [
  another(({ words }) => words.request),
  {
    when: { name: "a question", holds: (_, { words }) => words.source === "announcement" },
    act: (context, { words }) => ({ keep: changed(context, words.request!, () => ({ asking: false })) }),
  },
  { to: "nothing_asked", act: context => done(context) },
];

// isMissed reports whether whoever goes elsewhere is told that it comes to nothing.
// Of a switch by itself they needn't be, but what they said after it may have been
// for the agent.
const isMissed = ({ words, why }: Rest) => why === "command" && (!!words.joined || isNaming(words.text));

// What waits for more goes with the chat. What is still to be written down doesn't,
// as it may have been said to that chat to its end.
const goneElsewhere: Moves<"GONE_ELSEWHERE"> = [{
  to: "nothing_asked",
  act: context => {
    const { keep: { earlier, ...rest }, do: effects } = done(context);
    return {
      keep: {
        ...rest, ...owing(context, ...earlier.flatMap(one => one.rest && isMissed(one.rest) ? [{ words: one.rest.words, moved: true }] : [])),
        earlier: earlier.map(one => Object.assign({}, one, { rest: undefined })).filter(one => !isOver(one)),
      },
      do: [...effects, ...earlier.flatMap((one): Effect[] => one.rest ? [{ do: "stop_waiting", request: one.request }] : [])],
    };
  },
}];

const anywhere = { WRITTEN: written, SENT_ANYWAY: sentAnyway, GOES_ON: goesOn, UNSENT: ignored, GONE_ELSEWHERE: goneElsewhere, ASKED_ABOUT: askedAbout, ALOUD: aloud } as const;
// Those that come here are of an earlier request.
const ofEarlier = { WENT_ON: [noRequest, { act: went }], TAKEN_UP: takenUp(), NO_MORE: [{ act: noMore }] } satisfies Partial<DeskRegion<State, Kind>["states"][State]>;

export const request: DeskRegion<State, Kind> = {
  starts: "nothing_asked",
  states: {
    nothing_asked: { ...anywhere, ...ofEarlier, ASKED_ABOUT: ignored, ALOUD: ignored },
    being_said: { ...anywhere, ...ofEarlier, UNSENT: unsent, WENT_ON: [noRequest, ...leads<"WENT_ON">({ act: went }, "being_said", "said")] },
    may_go_on: { ...anywhere, ...ofEarlier, NO_MORE: leads<"NO_MORE">({ act: noMore }, "may_go_on", "said") },
    said: { ...anywhere, ...ofEarlier, TAKEN_UP: takenUp("said") },
  },
};
