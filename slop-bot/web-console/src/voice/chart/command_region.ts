import { answerToCommand, isAboutHeld, isOfList, type Ask, type CommandAnswer, type CommandQuestion } from "../command_question";
import type { Utterance } from "../outbox";
import { parseCommand, type Command } from "../phrases";
import { identityOf, isChoosing } from "../questions";
import type { Work } from "../switchboard";
import { clip, notDone } from "../wording";
import type { Context, DeskMoves, DeskRegion, Did, Effect, Event, Of } from "./desk_chart";
import { canSend } from "./held_region";
import { ignored } from "./statechart";

// What the user asked of the page itself: whether it is still looked for, or
// they have to say more first. Only the newest counts, and the user is told of one
// that it took the place of.

type State = "idle" | "seeking" | "asking";
type Kind = "RUN" | "MAKE_CHAT" | "ASK" | "GO_TO" | "FOUND" | "YES" | "NO" | "AS_MESSAGE" | "PICK" | "SEND_HELD" | "DISMISS_HELD" | "HUSH" | "TURNED" | "ANSWER" | "ASKING" | "AWAY" | "HANDS_FREE_OFF";
type Moves<T extends Event["type"]> = DeskMoves<State, T>;

// What the user said that nothing was done about, and wasn't told of yet. moved:
// they went to another chat first.
interface Undone {
  words: Utterance;
  moved: boolean;
}

export interface Commands {
  // What is asked about a command to the page. It comes before the other.
  command?: CommandQuestion;
  // Counts what was asked about commands.
  keys: number;
  // Counts what was looked for. Only the last one's findings count.
  job: number;
  // What the user said that has something looked for.
  sought?: Utterance;
  undone: readonly Undone[];
}

export const nothingCommanded: Commands = { keys: 0, job: 0, undone: [] };

const look: Effect = { do: "look" };

const isSame = (words: Utterance, command: Command) => JSON.stringify(parseCommand(words.text)) === JSON.stringify(command);

// owing is what the user is still to be told of, with those words too.
export const owing = ({ undone }: Context, ...all: Undone[]): Pick<Context, "undone"> => ({ undone: [...undone, ...all] });

// ownUp tells of what wasn't done. A long one is whole on screen alone, as Slop Voice
// would cut off the end of what is said. It is no aside, as it quotes the user, who
// may well say that again.
function ownUp({ undone }: Context): Did {
  if (!undone.length) return {};
  return {
    keep: { undone: [] },
    do: [
      { do: "notice", text: undone.map(({ words, moved }) => notDone(words.text, moved)).join(" "), too: true },
      ...undone.map(({ words, moved }): Effect => ({ do: "say_anew", words: { text: notDone(clip(words.text), moved), source: "announcement" } })),
    ],
  };
}

// and does one thing after another.
function and(context: Context, first: Did, next: (context: Context) => Did): Did {
  const then = next({ ...context, ...first.keep });
  return { keep: { ...first.keep, ...then.keep }, do: [...first.do ?? [], ...then.do ?? []] };
}

// givenUp is what a new command takes the place of, if that comes to nothing: it is
// still looked for, or asked about. A chat that may have been made is no such, nor
// are held words, which stay where they are.
function givenUp({ command, sought }: Context, looking: boolean): Utterance | undefined {
  if (!command) return looking ? sought : undefined;
  return isAboutHeld(command) || command.ask.kind === "unconfirmed" ? undefined : command;
}

// inPlace has a new command take the place of the last. Said again, that isn't
// given up.
const inPlace = (act: (context: Context, event: Of<"RUN">) => Did) => (context: Context, event: Of<"RUN">): Did => {
  const before = givenUp(context, event.looking);
  const { undone } = owing(context, ...(before ? [{ words: before, moved: false }] : []));
  return and(context, { keep: { undone: undone.filter(({ words }) => !isSame(words, event.command)) } }, next => act(next, event));
};

// closes is for when nothing takes the place of what was asked.
const closes = ({ command }: Context): Effect[] => command && isChoosing(command) ? [{ do: "stopped_choosing" }] : [];

// leave ends with nothing asked nor looked for.
const leave = (context: Context, ...then: Effect[]): Did => ({ keep: { command: undefined, sought: undefined }, do: [...closes(context), look, ...then] });

// leaveList is leave for whoever stays in this chat. The list that was opened to
// choose from goes, and the microphone is on all the while.
function leaveList(context: Context, ...then: Effect[]): Did {
  if (!isOfList(context.command)) return leave(context, ...then);
  const { keep, do: all = [] } = leave(context, { do: "hide_list" }, ...then);
  return { keep: { ...keep, away: false }, do: all };
}

const seek = (context: Context, work: Work): Did => {
  const job = context.job + 1;
  return { keep: { command: undefined, job, sought: work.said }, do: [...closes(context), look, { do: "seek", job, work }] };
};

const ask = ({ keys }: Context, { chat, text, doubts }: Utterance, about: Ask): Did => ({
  keep: { sought: undefined, keys: keys + 1, command: { key: keys + 1, chat, text, doubts, ask: about, aloud: about.kind !== "unconfirmed" } }, do: [look],
});

// askLast owns up first, so that the question is what the user hears last.
const askLast = (context: Context, said: Utterance, about: Ask) => and(context, ownUp(context), next => ask(next, said, about));

// agree is a yes to what is asked.
function agree(context: Context): Did {
  const { chat, text, doubts, ask: about } = context.command!;
  const said = { chat, text, doubts };
  switch (about.kind) {
    case "confirm": return seek(context, { said, command: about.command });
    case "none": return seek(context, { said, command: { do: "create", for: about.target } });
    case "unconfirmed": return seek(context, { said, wanted: about.wanted });
    case "held": return leave(context, { do: "send_held", key: about.held });
    case "clear": return leave(context, { do: "dismiss_held", key: about.held, all: about.count > 1 });
    default: return {};
  }
}

function refuse(context: Context): Did {
  const about = context.command!.ask;
  return leaveList(context, ...(about.kind === "held" ? [{ do: "dismiss_held" as const, key: about.held, all: false }] : []));
}

const asMessage = (context: Context) => leaveList(context, { do: "send_words", said: context.command! });

const heldOf = ({ command }: Context) => {
  const about = command?.ask;
  return about?.kind === "held" || about?.kind === "clear" ? about.held : undefined;
};

type Is = CommandAnswer["is"];
const understood = ({ command }: Context, { id, text, unclear }: Of<"ANSWER">) =>
  command && id === identityOf(command) ? answerToCommand(command, text, unclear) : undefined;

const says = (name: string, ...all: Is[]) => ({
  name, holds: (context: Context, event: Of<"ANSWER">) => { const answer = understood(context, event); return !!answer && all.includes(answer.is); },
});

const isSought = ({ ask: { kind } }: CommandQuestion) => kind === "confirm" || kind === "none" || kind === "unconfirmed";

// What voice says of it comes to the same as a tap.
const andAnswered = ({ keep, do: all = [] }: Did): Did => ({ keep, do: [...all, { do: "answered" }] });

const answer: Moves<"ANSWER"> = [
  { when: { name: "yes, look for it", holds: (context, event) => understood(context, event)?.is === "yes" && isSought(context.command!) }, to: "seeking", act: context => andAnswered(agree(context)) },
  { when: says("yes, send it", "yes"), to: "idle", act: context => andAnswered(agree(context)) },
  { when: says("no", "no"), to: "idle", act: context => andAnswered(refuse(context)) },
  { when: says("all of them", "all"), to: "idle", act: context => andAnswered(leave(context, { do: "dismiss_held", key: heldOf(context)!, all: true })) },
  { when: says("only that one", "newest"), to: "idle", act: context => andAnswered(leave(context, { do: "dismiss_held", key: heldOf(context)!, all: false })) },
  { when: says("for the agent", "message"), to: "idle", act: context => andAnswered(asMessage(context)) },
  {
    when: says("a chat", "chat"), to: "idle",
    act: (context, event) => {
      const chosen = understood(context, event);
      return andAnswered(leave(context, ...(chosen?.is === "chat" ? [{ do: "go" as const, chat: chosen.chat, made: false }] : [])));
    },
  },
  {
    when: says("another number", "instead"),
    act: (context, event) => {
      const other = understood(context, event);
      return other?.is === "instead" ? andAnswered(ask(context, context.command!, other.ask)) : {};
    },
  },
  // The question region says so.
  {},
];

const isAsked = { name: "the open question", holds: ({ command }: Context, { key }: { key: number }) => command?.key === key };

const turned: Moves<"TURNED"> = [{ to: "idle", act: context => leave(context) }];

const anywhere = {
  RUN: [
    {
      // One said without "chat" is asked about once it is known to be a switch.
      when: { name: "in doubt", holds: (_, { command, said }) => said.doubts.length > 0 && ((command.do === "switch" && !command.loose) || command.do === "create") },
      to: "asking", act: inPlace((context, { command, said }) => askLast(context, said, { kind: "confirm", command, doubts: said.doubts })),
    },
    { to: "seeking", act: inPlace((context, { command, said }) => seek(context, { command, said })) },
  ] satisfies Moves<"RUN">,
  MAKE_CHAT: [{ to: "seeking", act: context => seek(context, { command: { do: "create" }, said: { chat: { id: "", title: "" }, text: "", doubts: [] } }) }] satisfies Moves<"MAKE_CHAT">,
  ASK: [{ to: "asking", act: (context, { said, ask: about }) => askLast(context, said, about) }] satisfies Moves<"ASK">,
  GO_TO: [{ to: "idle", act: (context, { chat, made }) => leave(context, { do: "go", chat, made }) }] satisfies Moves<"GO_TO">,
  TURNED: turned,
  // The user has heard which chat this is.
  ASKING: [{ when: { name: "just come to the chat", holds: (_, { anew }) => anew }, act: ownUp }, {}] satisfies Moves<"ASKING">,
};

const nothingAsked = { YES: ignored, NO: ignored, AS_MESSAGE: ignored, PICK: ignored, SEND_HELD: ignored, DISMISS_HELD: ignored, HUSH: ignored, ANSWER: ignored, AWAY: ignored, HANDS_FREE_OFF: ignored } as const;

export const command: DeskRegion<State, Kind> = {
  starts: "idle",
  states: {
    idle: { ...anywhere, ...nothingAsked, FOUND: ignored },
    seeking: {
      ...anywhere, ...nothingAsked,
      // Whoever only told the page to go somewhere has gone somewhere by now.
      TURNED: [
        {
          when: { name: "more than a command was looked for", holds: ({ sought }, { looking }) => looking && !!sought?.joined }, to: "idle",
          act: context => and(context, { keep: owing(context, { words: context.sought!, moved: true }) }, next => leave(next)),
        },
        ...turned,
      ],
      FOUND: [
        { when: { name: "the last search", holds: ({ job }, event) => event.job === job }, to: "idle", act: (context, { problem }) => and(context, leave(context, ...(problem ? [{ do: "tell" as const, text: problem }] : [])), ownUp) },
        {},
      ],
    },
    asking: {
      ...anywhere, ANSWER: answer, FOUND: ignored,
      // Whoever is asked was told before.
      ASKING: ignored,
      YES: [
        { when: { name: "something to look for", holds: (context, event) => isAsked.holds(context, event) && isSought(context.command!) }, to: "seeking", act: agree },
        { when: { name: "something held", holds: (context, { key }) => context.command?.key === key && isAboutHeld(context.command) }, to: "idle", act: agree },
        {},
      ],
      NO: [{ when: isAsked, to: "idle", act: refuse }, {}],
      AS_MESSAGE: [{ when: isAsked, to: "idle", act: asMessage }, {}],
      PICK: [{ when: isAsked, to: "idle", act: (context, { chat }) => leave(context, { do: "go", chat, made: false }) }, {}],
      SEND_HELD: [{ when: { name: "asked about it", holds: (context, { key }) => heldOf(context) === key && canSend(context, key) }, to: "idle", act: context => leave(context) }, {}],
      DISMISS_HELD: [{ when: { name: "asked about it, and a tap", holds: (context, { key, aloud }) => !aloud && heldOf(context) === key }, to: "idle", act: context => leave(context) }, {}],
      // Nothing but the list shows what is asked of it, and nobody can answer there
      // without the microphone.
      AWAY: [{ when: { name: "the list it is about is gone", holds: ({ command: open }, { list }) => isOfList(open) && !list }, to: "idle", act: context => leave(context) }, {}],
      HANDS_FREE_OFF: [{ when: { name: "asked over the list", holds: ({ command: open }) => isOfList(open) }, to: "idle", act: context => leave(context) }, {}],
      HUSH: [{ act: ({ command: open }) => ({ keep: { command: { ...open!, aloud: false } }, do: [look] }) }],
    },
  },
};
