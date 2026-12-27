import { describe, expect, it } from "vitest";
import { alike, sameSound } from "./alike";
import { choiceAmong, find, isOnlyChoice, mayGoOn, parseAnswer, parseCommand } from "./phrases";

const ticket = (id: string) => ({ kind: "ticket", id });
const name = (n: string) => ({ kind: "name", name: n });

describe("commands", () => {
  it.each([
    ["Switch to the slop voice chat.", { do: "switch", to: name("slop voice") }],
    ["Switch to the T-chat.", { do: "switch", to: name("t") }],
    ["Switch to the QChat.", { do: "switch", to: name("q") }],
    ["Switch to the A chat.", { do: "switch", to: name("a") }],
    ["Please switch to the chat about slop voice", { do: "switch", to: name("slop voice") }],
    ["Switch to the voice chat, the second one.", { do: "switch", to: name("voice") }],
    ["Switch to the voice chat... The second one.", { do: "switch", to: name("voice") }],
    ["Open the chat for ticket 239.", { do: "switch", to: ticket("239") }],
    ["Go to the ticket #239 chat, please.", { do: "switch", to: ticket("239") }],
    ["Switch to the conversation for ticket number two three nine", { do: "switch", to: ticket("239") }],
    ["Open the chat for repository slop-factory", { do: "switch", to: { kind: "repository", name: "slop-factory" } }],
    ["New chat.", { do: "create" }],
    ["OK, start a new conversation, please.", { do: "create" }],
    ["Start the new chat", { do: "create" }],
    ["Open a new chat", { do: "create" }],
    ["Open the new chat.", { do: "create", unlessNew: true }],
    ["The new chat", { do: "create", unlessNew: true }],
    ["Switch to the new chat", { do: "switch", to: name("new") }],
    ["New chat for ticket 239", { do: "create", for: ticket("239") }],
    ["Create a chat for ticket 239", { do: "create", for: ticket("239") }],
    ["New chat in the slop factory repo", { do: "create", for: { kind: "repository", name: "slop factory" } }],
    ["New chat called Release Planning.", { do: "create", title: "Release Planning" }],
    ["new chat about release planning", { do: "create", title: "Release planning" }],
    ["New chat for ticket 7 called Loose ends", { do: "create", for: ticket("7"), title: "Loose ends" }],
    ["Go back to the last chat.", { do: "back" }],
    ["Switch to the previous conversation", { do: "back" }],
    ["Which chat is this?", { do: "which" }],
    ["What conversation am I in?", { do: "which" }],
    ["Switch chat", { do: "list" }],
    ["Show me my recent chats", { do: "list" }],
    ["Switch to another chat.", { do: "other", name: "another" }],
    ["Go to a different chat, please", { do: "other", name: "different" }],
    ["Take me to some other chat", { do: "other", name: "some other" }],
    ["Can you switch to the other conversation?", { do: "other", name: "other" }],
    ["Open one of my other chats.", { do: "other" }],
    ["Switch to the other planets chat", { do: "switch", to: name("other planets") }],
  ])("%s", (text, want) => { expect(parseCommand(text)).toEqual(want); });

  it.each([
    ["Call this chat Mars.", "Mars"], ["Call this chat, Mars, please.", "Mars"], ["Name this conversation “Mars.”", "Mars"],
    ["Rename this chat to release planning", "Release planning"], ["Please rename this conversation to the API v2 work.", "The API v2 work"],
    ["Change this chat’s name to Mars", "Mars"], ["Change the name of this chat to Mars!", "Mars"],
  ])("renames: %s", (text, title) => { expect(parseCommand(text)).toEqual({ do: "rename", title }); });

  it.each([
    ["Change the name back.", true], ["Change this chat's name back", false], ["Put the name of this chat back", false],
  ])("gives the old name back: %s", (text, loose) => { expect(parseCommand(text)).toEqual({ do: "unname", loose }); });

  it.each([
    "Call the chat service.", "Rename the chat component to Mars.", "Rename this chat component to Mars.", "Rename this file to Mars.", "Call this Mars.",
    "Call this chat something better.", "Rename this chat to whatever fits", "Call this chat", "Rename this chat to",
    "Rename this chat to what we said we would call it in the plan", "Change the name back to Mars in the config.",
  ])("leaves the agent the naming: %s", text => { expect(parseCommand(text)).toBeUndefined(); });

  it.each([
    "Switch to ticket 239.",
    "Fix the new chat button.",
    "The new chat is broken.",
    "Start a new chat for ticket 239 and tell it to merge everything that is ready.",
    "New chat about why the build is slow and what we could do to fix it soon",
    "Which chat is this ticket about?",
    "Go back to the plan we had in the last chat and use that.",
    "Delete the last chat.",
    "Summarise the last chat for me.",
    "Yes.",
    "",
    "Switch to ticket 239 and merge it.",
    "Go to the repository slop-factory",
    "Switch to the",
  ])("leaves the agent: %s", text => { expect(parseCommand(text)).toBeUndefined(); });

  // Said without "chat", what the chats are called decides.
  it.each([
    ["Switch to the long job", "long job", "asks"],
    ["Switch to the long job cat.", "long job cat", "asks"],
    ["OK, take me back to the long jog", "long jog", "asks"],
    ["Switch to the new API", "new api", "asks"],
    ["Go to the docs and fix the link.", "docs and fix the link", "asks"],
    ["Open the long job", "long job", "exact"],
    ["Open a pull request for the chat page.", "pull request for the chat page", "exact"],
    ["Open the chat settings page.", "chat settings page", "exact"],
  ])("may switch: %s", (text, n, loose) => { expect(parseCommand(text)).toEqual({ do: "switch", to: name(n), loose }); });

  it.each([
    ["Switch to the", true], ["go to", true], ["Please open the", true], ["Switch to the long job.", true], ["Open the long job", true],
    ["Call this chat", true], ["Rename this chat to", true], ["Change this chat’s name", true], ["Call this chat release", true], ["Call the chat", false],
    ["Switch to the long job chat.", false], ["Switch to the chat for ticket 239", false], ["Fix the bug.", false], ["Switch to ticket 239.", false],
  ])("%s may go on: %s", (text, more) => { expect(mayGoOn(text)).toBe(more); });
});

describe("answers", () => {
  it.each([
    ["Yes.", { is: "yes" }], ["Yes, that's right.", { is: "yes" }], ["Yeah, send it!", { is: "yes" }],
    ["No.", { is: "no" }], ["No, thanks.", { is: "no" }], ["Never mind", { is: "no" }], ["Don’t send it.", { is: "no" }],
    ["No, 234.", { is: "number", id: "234" }], ["Ticket 234", { is: "number", id: "234" }],
    ["Not 230, 234.", { is: "number", id: "234" }], ["I said two three four.", { is: "number", id: "234" }],
    ["The second one.", { is: "choice", at: 1 }], ["the last", { is: "choice", at: -1 }], ["Option two", { is: "choice", at: 1 }],
    ["Switch to the second one.", { is: "choice", at: 1 }], ["Please go to the first one", { is: "choice", at: 0 }],
    ["I said the second one", { is: "choice", at: 1 }], ["No, the second one.", { is: "choice", at: 1 }],
    ["Open the last one", { is: "choice", at: -1 }], ["Take me to the third chat.", { is: "choice", at: 2 }],
    ["Send it as a message.", { is: "message" }],
  ])("%s", (text, want) => { expect(parseAnswer(text)).toEqual(want); });

  it.each([
    ["two hundred and thirty-four", "234"], ["two hundred thirty four", "234"], ["two thirty-four", "234"], ["two oh four", "204"],
    ["two hundred", "200"], ["twenty one", "21"], ["fourteen", "14"], ["two fourteen", "214"], ["one thousand and five", "1005"],
    ["twelve hundred and six", "1206"], ["two thousand three hundred and forty", "2340"],
  ])("knows %s for a number", (text, id) => { expect(parseAnswer(text)).toEqual({ is: "number", id }); });

  it.each([
    "two hundred and", "hundred", "twenty thirty", "twenty fourteen", "fourteen two", "twenty one two", "two hundred three hundred", "and two", "one thousand thousand",
  ])("isn't sure what number is: %s", text => { expect(parseAnswer(text)).toBeUndefined(); });

  it.each([
    "Yes, but use the other branch.", "Yes and no.", "No, 230 or 234.", "230, 234", "Is it?", "Not 230.", "Yesterday", "Don't stop", "No, merge it", "",
    "Go back to the last chat", "Switch to the second one and merge it.", "Fix the second one.",
  ])("isn't sure of: %s", text => { expect(parseAnswer(text)).toBeUndefined(); });
});

describe("a choice among chats of one name", () => {
  it.each([
    ["The second voice chat.", 1], ["Go to the second voice chat", 1], ["I want the first voice chat", 0], ["The second one.", 1],
    ["The second release chat.", undefined], ["Fix the second voice chat", undefined], ["The voice chat", undefined],
  ])("%s", (text, at) => { expect(choiceAmong(text, "voice")).toEqual(at === undefined ? undefined : { is: "choice", at }); });
});

describe("only a choice", () => {
  it.each([
    ["The second one.", true], ["Switch to the second one.", true], ["Number two", true],
    ["Switch to the second chat.", false], ["Go back to the last chat", false], ["Fix the second one.", false], ["Yes.", false],
  ])("%s: %s", (text, only) => { expect(isOnlyChoice(text)).toBe(only); });
});

describe("names", () => {
  const all = [{ title: "Slop Voice planning" }, { title: "Slop-Factory review", also: "slop-factory" }, { title: "Café menu" }, { title: "Review" }];
  const titles = (n: string) => { const { clear, found } = find(n, all); return [clear, ...found.map(({ title }) => title)]; };
  it.each([
    ["slop voice", [true, "Slop Voice planning"]],
    ["voice planning", [true, "Slop Voice planning"]],
    ["review", [true, "Review"]],
    ["cafe", [true, "Café menu"]],
    ["slop", [true, "Slop Voice planning", "Slop-Factory review"]],
    ["slop voice billing", [false, "Slop Voice planning"]],
    ["the", [false]],
    ["accounts", [false]],
    ["voise planing", [false, "Slop Voice planning"]],
    ["menu caff", [false, "Café menu"]],
  ])("%s", (said, want) => { expect(titles(said)).toEqual(want); });

  // Said without "chat": only a chat's own name is clear, and a near one has
  // all of a title in it, misheard perhaps, and one word more or less.
  const chats = [{ title: "Long job" }, { title: "API work" }, { title: "Slop Voice planning" }, { title: "Docs" }];
  const loosely = (n: string) => { const { clear, found } = find(n, chats, true); return [clear, ...found.map(({ title }) => title)]; };
  it.each([
    ["long job", [true, "Long job"]],
    ["the long job", [true, "Long job"]],
    ["long job cat", [false, "Long job"]],
    ["long jog", [false, "Long job"]],
    ["the long jog cat", [false, "Long job"]],
    ["job", [false, "Long job"]],
    ["slop voice", [false, "Slop Voice planning"]],
    ["the docs", [true, "Docs"]],
    ["new api", [false]],
    ["the new api", [false]],
    ["docs and fix the link", [false]],
    ["long running job", [false, "Long job"]],
    ["long story", [false]],
    ["long long", [false]],
  ])("loosely %s", (said, want) => { expect(loosely(said)).toEqual(want); });
});

const look = (n: string, titles: string[], loose = false) => {
  const { clear, found, alike: same } = find(n, titles.map(title => ({ title })), loose);
  return [clear, found.map(({ title }) => title), same.map(({ title }) => title)];
};

describe("names that sound the same", () => {
  it.each([
    ["t", "Tea"], ["tee", "Tea"], ["tea", "T"], ["c", "Sea"], ["b", "Bee"], ["queue", "Q"], ["you", "U"], ["are", "R"], ["why", "Y"],
    ["to", "Two"], ["2", "Two"], ["for", "Four"], ["ate", "Eight"], ["write path", "Right path"], ["plan b", "Plan Bee"],
  ])("only %s is near %s", (said, title) => {
    expect(look(said, [title, "Slop Voice planning", "Team"])).toEqual([false, [title], []]);
    expect(look(said, [title, "Slop Voice planning", "Team"], true)).toEqual([false, [title], []]);
  });

  it("finds a name of one small word", () => {
    expect(look("a", ["A", "Docs"])).toEqual([true, ["A"], []]);
    expect(look("the", ["A", "Docs"])).toEqual([false, [], []]);
  });

  it("tells of those that sound the same as a clear one", () => {
    expect(look("tea", ["Tea", "Tee", "Team"])).toEqual([true, ["Tea"], ["Tee"]]);
    expect(look("tea", ["Tea planning", "Tee planning"])).toEqual([true, ["Tea planning"], ["Tee planning"]]);
  });
});

describe("words alike", () => {
  it.each([["t", "tea"], ["v", "vee"], ["z", "zee"], ["8", "ate"], ["to", "two"]])("%s and %s sound the same", (a, b) => {
    expect(sameSound(a, b)).toBe(true);
    expect(alike(a, b)).toBe(true);
  });

  it.each([["t", "d"], ["b", "p"], ["tea", "team"], ["no", "on"]])("%s and %s don't", (a, b) => { expect(sameSound(a, b)).toBe(false); });

  it.each([
    ["job", "jog"], ["planning", "planing"], ["phase", "faze"], ["review", "preview"], ["release", "relaese"], ["cafe", "caff"],
  ])("%s and %s", (a, b) => { expect(alike(a, b)).toBe(true); });

  it.each([
    ["on", "an"], ["job", "jam"], ["deploy", "destroy"], ["long", "story"], ["voice", "invoice"],
  ])("not %s and %s", (a, b) => { expect(alike(a, b)).toBe(false); });
});
