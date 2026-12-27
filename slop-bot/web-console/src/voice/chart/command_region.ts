import { answerToCommand, type Ask, type CommandAnswer, type CommandQuestion } from "../command_question";
import type { Utterance } from "../outbox";
import { identityOf, isChoosing } from "../questions";
import type { Work } from "../switchboard";
import type { Context, DeskMoves, DeskRegion, Did, Effect, Event, Of } from "./desk_chart";
import { canSend } from "./held_region";
import { ignored } from "./statechart";

// What the user asked of the page itself: whether it is still looked for, or
// they have to say more first. Only the newest counts.

type State = "idle" | "seeking" | "asking";
type Kind = "RUN" | "MAKE_CHAT" | "ASK" | "GO_TO" | "FOUND" | "YES" | "NO" | "AS_MESSAGE" | "PICK" | "SEND_HELD" | "DISMISS_HELD" | "HUSH" | "TURNED" | "ANSWER";
type Moves<T extends Event["type"]> = DeskMoves<State, T>;

const look: Effect = { do: "look" };

// closes is for when nothing takes the place of what was asked.
const closes = ({ command }: Context): Effect[] => command && isChoosing(command) ? [{ do: "stopped_choosing" }] : [];

// leave ends with nothing asked nor looked for.
const leave = (context: Context, ...then: Effect[]): Did => ({ keep: { command: undefined }, do: [...closes(context), look, ...then] });

const seek = (context: Context, work: Work): Did => {
  const job = context.job + 1;
  return { keep: { command: undefined, job }, do: [...closes(context), look, { do: "seek", job, work }] };
};

const ask = ({ keys }: Context, { chat, text, doubts }: Utterance, about: Ask): Did => ({
  keep: { keys: keys + 1, command: { key: keys + 1, chat, text, doubts, ask: about, aloud: about.kind !== "unconfirmed" } }, do: [look],
});

// agree is a yes to what is asked.
function agree(context: Context): Did {
  const { chat, text, doubts, ask: about } = context.command!;
  const said = { chat, text, doubts };
  switch (about.kind) {
    case "confirm": return seek(context, { said, command: about.command });
    case "none": return seek(context, { said, command: { do: "create", for: about.target } });
    case "unconfirmed": return seek(context, { said, wanted: about.wanted });
    case "held": return leave(context, { do: "send_held", key: about.held });
    default: return {};
  }
}

function refuse(context: Context): Did {
  const about = context.command!.ask;
  return leave(context, ...(about.kind === "held" ? [{ do: "dismiss_held" as const, key: about.held, all: false }] : []));
}

const asMessage = (context: Context) => leave(context, { do: "send_words", said: context.command! });

const heldOf = ({ command }: Context) => command?.ask.kind === "held" ? command.ask.held : undefined;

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
  { when: says("no to all", "all"), to: "idle", act: context => andAnswered(leave(context, { do: "dismiss_held", key: heldOf(context)!, all: true })) },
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

const anywhere = {
  RUN: [
    {
      // One said without "chat" is asked about once it is known to be a switch.
      when: { name: "in doubt", holds: (_, { command, said }) => said.doubts.length > 0 && ((command.do === "switch" && !command.loose) || command.do === "create") },
      to: "asking", act: (context, { command, said }) => ask(context, said, { kind: "confirm", command, doubts: said.doubts }),
    },
    { to: "seeking", act: (context, { command, said }) => seek(context, { command, said }) },
  ] satisfies Moves<"RUN">,
  MAKE_CHAT: [{ to: "seeking", act: context => seek(context, { command: { do: "create" }, said: { chat: { id: "", title: "" }, text: "", doubts: [] } }) }] satisfies Moves<"MAKE_CHAT">,
  ASK: [{ to: "asking", act: (context, { said, ask: about }) => ask(context, said, about) }] satisfies Moves<"ASK">,
  GO_TO: [{ to: "idle", act: (context, { chat, made }) => leave(context, { do: "go", chat, made }) }] satisfies Moves<"GO_TO">,
  TURNED: [{ to: "idle", act: context => leave(context) }] satisfies Moves<"TURNED">,
};

const nothingAsked = { YES: ignored, NO: ignored, AS_MESSAGE: ignored, PICK: ignored, SEND_HELD: ignored, DISMISS_HELD: ignored, HUSH: ignored, ANSWER: ignored } as const;

export const command: DeskRegion<State, Kind> = {
  starts: "idle",
  states: {
    idle: { ...anywhere, ...nothingAsked, FOUND: ignored },
    seeking: {
      ...anywhere, ...nothingAsked,
      FOUND: [
        { when: { name: "the last search", holds: ({ job }, event) => event.job === job }, to: "idle", act: (context, { problem }) => leave(context, ...(problem ? [{ do: "tell" as const, text: problem }] : [])) },
        {},
      ],
    },
    asking: {
      ...anywhere, ANSWER: answer, FOUND: ignored,
      YES: [
        { when: { name: "something to look for", holds: (context, event) => isAsked.holds(context, event) && isSought(context.command!) }, to: "seeking", act: agree },
        { when: { name: "something to send", holds: (context, { key }) => context.command?.key === key && context.command.ask.kind === "held" }, to: "idle", act: agree },
        {},
      ],
      NO: [{ when: isAsked, to: "idle", act: refuse }, {}],
      AS_MESSAGE: [{ when: isAsked, to: "idle", act: asMessage }, {}],
      PICK: [{ when: isAsked, to: "idle", act: (context, { chat }) => leave(context, { do: "go", chat, made: false }) }, {}],
      SEND_HELD: [{ when: { name: "asked about it", holds: (context, { key }) => heldOf(context) === key && canSend(context, key) }, to: "idle", act: context => leave(context) }, {}],
      DISMISS_HELD: [{ when: { name: "asked about it, and a tap", holds: (context, { key, aloud }) => !aloud && heldOf(context) === key }, to: "idle", act: context => leave(context) }, {}],
      HUSH: [{ act: ({ command: open }) => ({ keep: { command: { ...open!, aloud: false } }, do: [look] }) }],
    },
  },
};
