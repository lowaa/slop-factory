import { describe, expect, it } from "vitest";
import type { Question } from "../outbox";
import { deskChart, type Context, type Event } from "./desk_chart";
import { openId } from "./question_region";

const question: Question = { key: 1, why: "doubts", chat: { id: "7", title: "Garden" }, text: "Merge ticket 47", doubts: [], aloud: true };
const id = openId({ question })!;
type Answer = Extract<Event, { type: "ANSWER" }>;
type Doubted = Extract<Event, { type: "ANSWER_DOUBTED" }>;
const said = (text: string, how: Partial<Answer> = {}): Answer => ({ type: "ANSWER", id, text, unclear: false, held: false, echo: false, at: 0, ...how });
const doubted = (text: string, why: Doubted["why"], how: Partial<Doubted> = {}): Doubted => ({ type: "ANSWER_DOUBTED", id, text, why, noise: false, held: false, at: 0, ...how });

function after(event: Event, count: number, of = id) {
  const begun = deskChart.begin();
  const missed: Context["missed"] = count ? { id: of, count, at: 0 } : undefined;
  return deskChart.next({ at: { ...begun.at, chat: "live", question: "open" }, context: { ...begun.context, question, put: id, missed } }, event);
}
const isTold = (...of: Parameters<typeof after>) => after(...of).effects.some(({ do: what }) => what === "read_question");

describe("whoever says something to a question that is no answer", () => {
  it.each([
    ["other words", said("And now the weather."), true, false],
    ["other words, a while after the last", said("And now the weather.", { at: 30_000 }), true, true],
    ["other words, by the button", said("And now the weather.", { held: true }), true, true],
    ["a call for help", said("Help."), true, true],
    ["an unclear yes", said("Yes.", { unclear: true }), true, true],
    ["an unclear yes that the page said too", said("Yes.", { unclear: true, echo: true }), true, false],
    ["a yes that is too short", doubted("Yes.", "brief"), true, true],
    ["another word that is too short", doubted("Weather.", "brief"), true, false],
    ["a cough", doubted("Hm.", "brief", { noise: true }), false, false],
    ["a yes from far away", doubted("Yes.", "distant"), true, false],
    ["help from far away", doubted("Help.", "distant"), true, false],
    ["other words from far away", doubted("And now the weather.", "distant"), false, false],
    ["what nobody said", doubted("Thank you.", "made_up"), false, false],
    ["the page's own yes", doubted("Yes.", "own"), true, false],
    ["the page's own yes, by the button", doubted("Yes.", "own", { held: true }), true, true],
  ])("hears of it: %s", (_, event, atFirst, inTheEnd) => {
    expect([isTold(event, 0), isTold(event, 3)]).toEqual([atFirst, inTheEnd]);
    // It is on screen in any case.
    expect(after(event, 3).effects).toContainEqual(expect.objectContaining({ do: "notice" }));
    expect(after(event, 3).snapshot.at.question).not.toBe("none");
  });

  it("is told anew of each question", () => {
    expect(isTold(said("And now the weather."), 3, "another")).toBe(true);
  });
});
