import { QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fixtureCache } from "../test/fixtures";
import { VoiceBench } from "../test/voice";
import { asked, asksOf } from "../test/voice_questions";
import { CommandCard } from "./command_card";
import type { Ask, CommandQuestion } from "./command_question";
import { answerToCommand } from "./command_question";
import { openQuestion, type DeskState } from "./desk";
import type { Question } from "./outbox";
import { answerToWords, askAgain, helpWith, hint } from "./questions";
import type { ChatState } from "./voice_chat";
import { DoubtfulCancel } from "./voice_page";
import { VoiceQuestion } from "./voice_question";

// Whatever is on a question's buttons has to work when it is said, as it is what
// people read. The buttons are those of the cards themselves, so a new one is tried
// without being put here.

let b: VoiceBench;
beforeEach(() => { vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "performance"] }); });
afterEach(() => {
  cleanup();
  b.desk.leave();
  vi.useRealTimers();
});

function card({ command, question, doubtfulCancel }: Pick<DeskState, "command" | "question" | "doubtfulCancel">) {
  const { desk } = b;
  if (doubtfulCancel) return <DoubtfulCancel desk={desk} turn={{ ...doubtfulCancel, aloud: true }} handsFree />;
  if (command) return <CommandCard question={command} desk={desk} handsFree />;
  return <VoiceQuestion question={question!} revise={() => {}} answer={text => desk.answer(question!.key, text)} forget={() => desk.forget(question!.key)} />;
}

function show(state: Pick<DeskState, "command" | "question" | "doubtfulCancel">) {
  render(<QueryClientProvider client={fixtureCache()}>{card(state)}</QueryClientProvider>);
  return within(screen.getByRole("heading").parentElement!).getAllByRole("button");
}

async function opened(kind: string) {
  b = new VoiceBench();
  b.renewAfterMs = 3_600_000;
  await asksOf(b, kind);
  return show(b.state);
}

// A chat's button has where it belongs on it too.
const labelOf = (button: HTMLElement) => button.textContent.split(" · ")[0];

const outcome = ({ state, chat, shown }: VoiceBench) => ({
  open: openQuestion(state), notice: state.notice, held: state.held.map(({ text }) => text), unsent: state.unsent.map(({ text }) => text),
  sent: chat.sent.map(({ text, chat: to }) => [to, text]), created: chat.created.length, cancelled: chat.cancelled, shown, chat: state.chat?.id,
});

describe.each(Object.keys(asked))("asked about %s", kind => {
  it("does at each button's words what a tap does", async () => {
    const labels = (await opened(kind)).map(labelOf);
    expect(labels.length).toBeGreaterThan(1);
    for (const [i, label] of labels.entries()) {
      /* oxlint-disable no-await-in-loop -- one conversation after another */
      cleanup();
      (await opened(kind))[i].click();
      await b.settle();
      const tapped = outcome(b);
      expect(tapped.open, label).toBeUndefined();
      // Alone, most are too short for Slop Voice to be sure of.
      for (const [said, reasons] of [[`${label}.`, []], [`${label}, please.`, []], [`${label}.`, ["brief"]]] as const) {
        cleanup();
        await opened(kind);
        await b.utters(said, reasons.map(reason => ({ words: said, reason })), undefined, 480);
        const { notice: _said, ...spoken } = outcome(b);
        const { notice: _tapped, ...rest } = tapped;
        expect(spoken, said).toEqual(rest);
      }
      /* oxlint-enable no-await-in-loop */
    }
  });

  it("names each button in the hint and to whoever asks for help", async () => {
    const labels = (await opened(kind)).filter(button => button.parentElement?.className === "voice-actions").map(labelOf);
    const open = openQuestion(b.state)!;
    for (const label of labels) {
      expect(hint(open).toLowerCase()).toContain(`“${label.toLowerCase()}”`);
      // Aloud, so that "stop" isn't taken for its echo, "cancel" and "start" go by other words.
      const aloud = { Cancel: "leave it", Start: "go ahead", "Yes, cancel it": "yes" }[label] ?? label.toLowerCase();
      for (const { text } of [helpWith(open), askAgain(open, { said: "Banana." })]) expect(text.toLowerCase()).toContain(`“${aloud}”`);
    }
  });
});

const chat: ChatState = { id: "7", title: "Tea", scope: { kind: "global", target: "" }, created: "", activity: "", working: false, queued: [], archived: false, resumable: true } as unknown as ChatState;
const commandOf = (ask: Ask): CommandQuestion => ({ key: 1, aloud: true, chat, text: "Open the tea chat.", doubts: [], ask });
const every: Record<Ask["kind"], Ask> = {
  confirm: { kind: "confirm", command: { do: "back" }, doubts: [] },
  which: { kind: "which", name: "tea", choices: [chat, { ...chat, id: "8", title: "Team" }], more: false },
  near: { kind: "near", name: "teas", choices: [chat], more: false },
  none: { kind: "none", target: { kind: "ticket", id: "240" } },
  held: { kind: "held", held: 1 },
  clear: { kind: "clear", held: 1, count: 2 },
  unconfirmed: { kind: "unconfirmed", wanted: { requestId: "r", title: "New chat", scope: { kind: "global", target: "" } } },
};

// Some are only answered on screen today. Their words are ready for when they aren’t.
describe("of any kind", () => {
  beforeEach(() => { b = new VoiceBench(); });

  it.each(Object.values(every))("a command's card has no button that isn't an answer: $kind", ask => {
    const command = commandOf(ask);
    const labels = show({ command }).map(labelOf);
    for (const label of labels) expect(answerToCommand(command, label, false), label).toBeDefined();
  });

  const whys: Record<Question["why"], true> = { doubts: true, moved: true, continue: true, refused: true, unknown: true };
  it.each(Object.keys(whys) as Question["why"][])("nor has that of words: %s", why => {
    const question: Question = { key: 1, chat, text: "Merge it.", doubts: [], why, aloud: true };
    const [no, yes] = show({ question }).map(labelOf);
    expect([no, yes].map(label => answerToWords(question, label, false)?.is)).toEqual(["no", "yes"]);
  });
});
