import type { Aloud } from "../echo";
import type { ChatName } from "../outbox";
import type { SpokenRequest } from "../spoken_request";
import { isForAnswer, mayStop } from "./listening";
import type { Context, DeskMoves, DeskRegion, Effect, Event, Of } from "./desk_chart";
import { newestHeld } from "./held_region";
import { openId } from "./question_region";
import { ignored } from "./statechart";

// Whose turn the microphone is for: the button's, or a hands-free conversation's,
// and whether the user is in the middle of saying something there. Whether it
// listens has no state of its own, as it follows from everything else (listens).

type State = "idle" | "holding" | "hands_free" | "hearing";
type Kind = "PRESS" | "RELEASE" | "SLIDE_OFF" | "MICROPHONE_OFF" | "HANDS_FREE_ON" | "END_HANDS_FREE" | "MUTE" | "AWAY" | "SPEECH_BEGAN" | "SPEECH_ENDED" | "CUT_SHORT";
type Moves<T extends Event["type"]> = DeskMoves<State, T>;

// What the user was looking at as they began to speak.
export interface Facing {
  chat: ChatName;
  turn?: string;
  // The turn had only just changed, so another may have been meant.
  recent?: boolean;
}

// Said is what goes along with an utterance until it is written down.
export interface Said extends Facing {
  // The question it answers, if one was open when it was begun. It is never
  // sent to the agent.
  answers?: string;
  // The question that was being read out as it began, hands-free, and which an
  // order to stop drops. Nothing else that it says counts. reading: which one of
  // it that was.
  over?: { id: string; reading: number };
  // Hands-free, a "yes" or "no" may be the last answer said again.
  repeats?: boolean;
  // Hands-free, what it is part of.
  request?: SpokenRequest;
  // Hands-free, the newest that was held back, and what the page was saying.
  held?: number;
  page?: Aloud[];
  // Hands-free, whether "cancel" was for something else than what is held.
  ends?: Ends;
  // The page had something of its own under way, or spoke of what is held, so that
  // "cancel" may be for that and not for the agent's turn.
  own?: boolean;
}

// Ends is whether there was anything else to end. maybe: the agent's turn had only
// just begun or ended.
type Ends = "something" | "maybe" | "nothing";

// What ends a hands-free conversation. left: the page is gone. microphone: it was refused or taken
// away. deaf: Slop Voice can't tell when someone speaks. closed: the chat
// takes no more prompts. cut_off: it is out of reach.
export type HandsFreeEnd = "user" | "left" | "hidden" | "lost" | "microphone" | "deaf" | "closed" | "cut_off";

const endings: Partial<Record<HandsFreeEnd, string>> = {
  hidden: "Hands-free ended, as this page was out of sight. Start it again to go on.",
  deaf: "Slop Voice can’t tell when you speak right now, so hands-free ended. You can still hold the button to talk.",
  cut_off: "Hands-free ended, as Slop-bot can’t be reached. Start it again once it is back.",
};

export const unfinished = "What you were saying was dropped. Nothing of it was sent.";
export const unrecorded = "Nothing was recorded. Hold until it says Listening, then talk.";

const tune: Effect = { do: "tune" };
const notice = (text?: string): Effect => ({ do: "notice", text });

// An answer begins once the question is silent, so it can't be the question's own
// words, heard through the microphone.
const press: Moves<"PRESS"> = [{
  to: "holding",
  act: (context, { facing }) => {
    const answers = openId(context);
    return { keep: { begun: { said: { ...facing, answers, own: isOwn(context, []) } }, pressedOver: answers }, do: [{ do: "unlock" }, { do: "open_microphone" }] };
  },
}];

// Only the user's own end of it clears what the page shows: they may not have seen it.
function ended(why: HandsFreeEnd, talking: boolean): Effect[] {
  const text = endings[why] ?? (talking ? unfinished : undefined);
  return text || why === "user" ? [notice(text)] : [];
}

const end = (...more: ("drop_words")[]): Moves<"END_HANDS_FREE"> => [{
  to: "idle",
  act: ({ begun }, { why }) => ({
    keep: { begun: undefined },
    do: [
      { do: "end_watch" }, { do: "discard_audio" }, { do: "stop_speaking" }, ...more.map(what => ({ do: what, said: begun!.said })),
      ...ended(why, more.length > 0), { do: "leave_hands_free", stays: why !== "left" },
    ],
  }),
}];

const mute: Moves<"MUTE"> = [
  { when: { name: "as it was", holds: (context, { muted }) => context.muted === muted } },
  { act: (_, { muted }) => ({ keep: { muted }, do: [notice(), tune] }) },
];

const away = (...more: Effect[]): Moves<"AWAY"> => [{ act: (_, event) => ({ keep: { away: event.away }, do: [{ do: "rest_held" }, ...more] }) }];

const wipe: Effect = { do: "wipe", unheard: true };

// endsWhat is what "cancel" would be for as the user begins to speak. In this order:
// what is read or said, the agent's work, what they asked that it doesn't have or
// answer yet, its question, and what the page looks for or waits to hear the rest of.
// A turn that has only just begun may be news to the user.
function endsWhat({ asked, playing, command, sought }: Context, { facing, page, owed }: Of<"SPEECH_BEGAN">): Ends {
  const speaks = [...page, ...playing.map(({ words }) => words)].some(({ news }) => !news);
  const isUnfinished = !!asked && (asked.saying > 0 || asked.parts.length > 0 || !!asked.rest);
  if (speaks || (!!facing.turn && !facing.recent) || owed || !!command || !!sought || isUnfinished) return "something";
  return facing.recent ? "maybe" : "nothing";
}

// isOwn reports whether the page looks for something, waits for the rest of a command,
// has a question that the user is yet to hear, or tells of what is held.
function isOwn(context: Context, page: Aloud[]) {
  const { asked, sought, playing } = context;
  return !!openId(context) || !!sought || asked?.rest?.why === "command" || [...page, ...playing.map(({ words }) => words)].some(({ news }) => news);
}

const began: Moves<"SPEECH_BEGAN"> = [
  {
    // It is nothing more of what the user asked, and so no part of it.
    when: { name: "a question may be answered", holds: (context, _, at) => isForAnswer({ at, context }) }, to: "hearing",
    act: (context, { utterance, facing, page }) => ({ keep: { begun: { utterance, said: { ...facing, answers: openId(context), page } } }, do: [wipe] }),
  },
  {
    when: { name: "a question is being read, and may be stopped", holds: (context, event, at) => !context.asked?.asking && mayStop({ at, context }, event) }, to: "hearing",
    act: (context, { utterance, facing, page }) => ({ keep: { begun: { utterance, said: { ...facing, over: { id: openId(context)!, reading: context.reading!.nth }, page } } }, do: [{ do: "notice", too: true }] }),
  },
  {
    to: "hearing",
    act: (context, event) => {
      const { utterance, facing, page, repeats, request } = event;
      const said = { ...facing, repeats, request, held: newestHeld(context), page, ends: endsWhat(context, event), own: isOwn(context, page) };
      return { keep: { begun: { utterance, said } }, do: [wipe, { do: "go_on", request }] };
    },
  },
];

const noHands = { MUTE: ignored, SPEECH_BEGAN: ignored, SPEECH_ENDED: ignored, CUT_SHORT: ignored, END_HANDS_FREE: ignored } as const;
const noButton = { PRESS: ignored, RELEASE: ignored, SLIDE_OFF: ignored, HANDS_FREE_ON: ignored, MICROPHONE_OFF: ignored } as const;

export const microphone: DeskRegion<State, Kind> = {
  starts: "idle",
  states: {
    idle: {
      ...noHands, PRESS: press, RELEASE: ignored, SLIDE_OFF: ignored, MICROPHONE_OFF: ignored, AWAY: away(),
      HANDS_FREE_ON: [{ to: "hands_free", act: () => ({ keep: { muted: false }, do: [{ do: "unlock" }, { do: "begin_watch" }, { do: "wipe" }, tune] }) }],
    },
    holding: {
      ...noHands, PRESS: press, HANDS_FREE_ON: ignored, AWAY: away(),
      RELEASE: [{ to: "idle", act: ({ begun }) => ({ keep: { begun: undefined }, do: [{ do: "take_down", said: begun!.said }, { do: "release_speech" }] }) }],
      SLIDE_OFF: [{
        to: "idle",
        // The browser's question about the microphone ends the first hold.
        act: (_, { opening }) => ({ keep: { begun: undefined }, do: [{ do: "discard_audio" }, notice(opening ? unrecorded : "Discarded. Nothing was sent."), { do: "release_speech" }] }),
      }],
      // It was taken away, or what was being said can't be written down.
      MICROPHONE_OFF: [{ to: "idle", act: () => ({ keep: { begun: undefined }, do: [{ do: "release_speech" }] }) }],
    },
    hands_free: {
      ...noButton, END_HANDS_FREE: end(), MUTE: mute, AWAY: away(tune), SPEECH_BEGAN: began, SPEECH_ENDED: ignored, CUT_SHORT: ignored,
    },
    hearing: {
      ...noButton, END_HANDS_FREE: end("drop_words"), MUTE: mute, AWAY: away(tune), SPEECH_BEGAN: began,
      SPEECH_ENDED: [
        { when: { name: "another utterance", holds: ({ begun }, { utterance }) => begun!.utterance !== utterance } },
        { to: "hands_free", act: ({ begun }, { utterance }) => ({ keep: { begun: undefined }, do: [{ do: "write_down", utterance, said: begun!.said }, tune] }) },
      ],
      CUT_SHORT: [{ to: "hands_free", act: ({ begun }) => ({ keep: { begun: undefined }, do: [{ do: "drop_words", said: begun!.said }, notice(unfinished)] }) }],
    },
  },
};
