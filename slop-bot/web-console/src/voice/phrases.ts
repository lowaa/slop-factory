import { alike, asHeard, sameSound } from "./alike";
import { isDropping } from "./held_orders";

// What the Voice page itself takes notice of. Everything here is a fixed
// phrase that has to be all that was said, as anything else is for the agent.

export type Target =
  | { kind: "ticket"; id: string }
  | { kind: "repository"; name: string }
  | { kind: "name"; name: string };

// loose: it was said without "chat", so it may be work for the agent instead.
// asks: a name near one of the chats' is asked about. exact: only a chat's own
// name will do.
export type Command =
  | { do: "switch"; to: Target; loose?: "asks" | "exact" }
  // Any but the open one. A chat may be called name, as in "Another".
  | { do: "other"; name?: string }
  // unlessNew: the newest one without a name will do, if there is one.
  | { do: "create"; for?: Exclude<Target, { kind: "name" }>; title?: string; unlessNew?: true }
  | { do: "back" }
  | { do: "rename"; title: string }
  // loose: it didn't say whose name, so it may be work for the agent instead.
  | { do: "unname"; loose: boolean }
  | { do: "which" }
  | { do: "list" };

export type Answer =
  | { is: "yes" | "no" | "message" }
  | { is: "number"; id: string }
  // Counted from 0, and -1 for the last.
  | { is: "choice"; at: number };

const small = `zero one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen
  sixteen seventeen eighteen nineteen`.split(/\s+/);
const tens = ["twenty", "thirty", "forty", "fifty", "sixty", "seventy", "eighty", "ninety"];
const joining = new Set(["and", "hundred", "thousand"]);

function plain(text: string) {
  return text.normalize("NFKC").toLowerCase().replace(/[’‘]/g, "'").replace(/[^\p{L}\p{N}#'\s-]/gu, " ").replace(/\s+/g, " ").trim();
}

const numberWords = (text: string) => text.toLowerCase().split(/[\s-]+/).map(word => word === "oh" ? "zero" : word);

// valueOf is what a number word adds.
function valueOf(word: string) {
  return tens.includes(word) ? 20 + 10 * tens.indexOf(word) : small.indexOf(word);
}

// isNumber reports whether words are all a number's, in digits or spelled.
export function isNumber(text: string) {
  return /^#?\d[\d,.-]*$/.test(text) || numberWords(text).every(word => valueOf(word) >= 0 || joining.has(word));
}

type Reading = (spelled: string[]) => number | undefined;

const upTo99: Reading = spelled => {
  const [first, second = 0] = spelled.map(valueOf);
  if (spelled.length === 1) return first > 0 ? first : undefined;
  return spelled.length === 2 && first >= 20 && second > 0 && second < 10 ? first + second : undefined;
};

// scaled reads what stands before and after "hundred" or "thousand".
function scaled(word: string, by: number, part: Reading): Reading {
  return spelled => {
    const at = spelled.indexOf(word);
    if (at < 0) return part(spelled);
    const many = part(spelled.slice(0, at));
    const rest = spelled.slice(at + 1);
    const more = rest.length ? part(rest[0] === "and" ? rest.slice(1) : rest) : 0;
    return many && more !== undefined ? many * by + more : undefined;
  };
}

const counted = scaled("thousand", 1000, scaled("hundred", 100, upTo99));

// "two thirty-nine" is 239.
const clipped: Reading = ([first, ...rest]) => {
  const hundreds = valueOf(first);
  const more = upTo99(rest);
  return hundreds > 0 && hundreds < 10 && more && more >= 10 ? hundreds * 100 + more : undefined;
};

// "239", "#239", "two three nine" and "two hundred and thirty-nine".
function numberIn(text: string): string | undefined {
  const digits = /^#?([1-9]\d{0,17})$/.exec(text);
  if (digits) return digits[1];
  const spelled = numberWords(text);
  const each = spelled.map(valueOf);
  if (each.length <= 6 && each[0] > 0 && each.every(value => value >= 0 && value < 10)) return each.join("");
  return (counted(spelled) ?? clipped(spelled))?.toString();
}

const chat = "(?:chat|conversation)";
// What stands before it after a name: "the T-chat" is how an engine may write "the tea chat".
const gap = "[ -]";
const the = "(?:the |my |our |that |an? )?";
const moveTo = "(?:(?:switch|change|go|move|jump) (?:back |over )?to|take me (?:back )?to)";
const go = `(?:${moveTo}|open|show me)`;
const making = "(?:start|create|open|make|begin)";
const place = "(first|second|third|last)";
// More words than this aren't a name, but work for the agent.
const longestName = 8;

const politeStart = /^(?:(?:please|ok|okay|hey|now|then|so|can you|could you|would you|let's|i want to|i'd like to) )+/;
const politeEnd = / (?:please|now|thanks|thank you)$/;

function target(said: string): Target | undefined {
  const named = /^(?:ticket|tickets)(?: number)? (.+)$/.exec(said);
  const id = named && numberIn(named[1]);
  if (id) return { kind: "ticket", id };
  const repository = /^(?:the )?(?:repo|repository) (.+)$/.exec(said) ?? /^(?:the )?(.+) (?:repo|repository)$/.exec(said);
  if (repository) return { kind: "repository", name: repository[1] };
  if (/^#\d+$/.test(said)) return { kind: "ticket", id: said.slice(1) };
  return said && said.split(" ").length <= longestName ? { kind: "name", name: said } : undefined;
}

type Rule = (said: string) => Command | undefined;

function rule(pattern: string, make: (...groups: (string | undefined)[]) => Command | undefined): Rule {
  const all = new RegExp(`^(?:${pattern})$`, "u");
  return said => {
    const match = all.exec(said);
    return match ? make(...match.slice(1)) : undefined;
  };
}

function creation(about?: string, called?: string): Command | undefined {
  const subject = about ? target(about) : undefined;
  if (about && !subject) return undefined;
  if (called && called.split(" ").length > longestName) return undefined;
  // "about release planning" is a name.
  if (subject?.kind === "name") return called ? undefined : { do: "create", title: subject.name };
  return { do: "create", for: subject, title: called };
}

function switching(name = ""): Command | undefined {
  const to = target(name);
  return to && { do: "switch", to };
}

// "Open the pull request" is work, so only a chat's own name is a switch.
// "Switch to ticket 7" may be too: a ticket or repository needs "chat".
const loosely = (loose: "asks" | "exact") => (name = ""): Command | undefined => {
  const to = target(name);
  if (to?.kind !== "name" || !words(name).length || /^(?:tickets?|repo|repository) /.test(name)) return undefined;
  return { do: "switch", to, loose };
};

const thisChat = `this ${chat}`;
const itsName = `(?:${thisChat}'?s (?:name|title)|the (?:name|title) of ${thisChat})`;
// "Call this chat something better" leaves the name to the agent.
const unnamed = /^(?:it|that|this|something|anything|whatever|what|when|if|once)(?: |$)/;

function renaming(title = ""): Command | undefined {
  if (unnamed.test(title) || title.split(" ").length > longestName) return undefined;
  return { do: "rename", title };
}

// In this order, as "new" and "last" aren't names. Add a phrase as a rule.
const rules: Rule[] = [
  rule(`(?:${go} |go |switch )?${the}?(?:back to )?(?:the |my )?(?:last|previous) ${chat}|(?:go|switch|take me) back(?: to ${the}(?:last |previous )?${chat})`, () => ({ do: "back" })),
  rule(`(?:call|name) ${thisChat} (.+)`, renaming),
  rule(`(?:rename ${thisChat}|change ${itsName}) to (.+)`, renaming),
  rule(`(?:change|put) ${itsName} back`, () => ({ do: "unname", loose: false })),
  rule("(?:change|put) the name back", () => ({ do: "unname", loose: true })),
  rule(`(?:which|what) ${chat} (?:is this|am i in|are we in|is open|is it)`, () => ({ do: "which" })),
  rule(`(?:switch|change|show|list|open|show me)(?: ${the}| all | all the | )?(?:recent )?${chat}s?`, () => ({ do: "list" })),
  rule(`(?:(?:open|show me) )?the new ${chat}`, () => ({ do: "create", unlessNew: true })),
  rule(`(?:${making} )?(?:an? |the )?(?:brand )?new ${chat}(?: (?:for|about|on|in) (?!.* called )(.+))?`, about => creation(about)),
  rule(`(?:${making} )?(?:an? |the )?(?:brand )?new ${chat}(?: (?:for|about|on|in) (.+))? (?:called|named|titled) (.+)`, creation),
  rule(`(?:start|create|make|begin) (?:an? )?${chat} (?:for|about|on|in) (.+)`, about => creation(about)),
  rule(`${go} ${the}(another|(?:some |any )?(?:other|different))${gap}${chat}s?`, name => ({ do: "other", name })),
  rule(`${go} (?:one|any|some) of ${the}(?:other )?${chat}s`, () => ({ do: "other" })),
  rule(`${go} ${the}${chat} (?:for|about|called|named|titled|on|with) (.+)`, switching),
  // Which of them is said too soon: their order isn't known until it is asked.
  rule(`${go} ${the}(.+)${gap}${chat} (?:the )?${place} one`, switching),
  rule(`${go} ${the}(.+)${gap}${chat}`, switching),
  // "QChat" is how Whisper wrote "the queue chat".
  rule(`${go} ${the}(\\p{L})${chat}`, switching),
  rule(`${moveTo} ${the}(.+)`, loosely("asks")),
  rule(`(?:open|show me) ${the}(.+)`, loosely("exact")),
];

const beginningOfSwitch = new RegExp(`^${go}(?: (?:the|my|our|that|an?))?$`, "u");
const beginningOfName = new RegExp(`^(?:(?:call|name) ${thisChat}|(?:rename ${thisChat}|change ${itsName})(?: to)?)$`, "u");

// mayGoOn reports whether what was said may be the start of a command, so
// that what comes next could change what it is.
export function mayGoOn(text: string) {
  const said = plain(text).replace(politeStart, "");
  if (beginningOfSwitch.test(said) || beginningOfName.test(said)) return true;
  const command = parseCommand(text);
  // Only a pause tells where a new name ends.
  return command?.do === "rename" || (command?.do === "switch" && !!command.loose);
}

// isNaming reports whether what was said gives the chat a new name, or is the start
// of that.
export function isNaming(text: string) {
  return beginningOfName.test(plain(text).replace(politeStart, "")) || parseCommand(text)?.do === "rename";
}

export function parseCommand(text: string): Command | undefined {
  const said = plain(text).replace(politeStart, "").replace(politeEnd, "");
  for (const read of rules) {
    const command = read(said);
    if (command) return "title" in command && command.title ? { ...command, title: asSaid(text, command.title) } : command;
  }
  return undefined;
}

// The name with the capitals and marks it was written down with.
function asSaid(text: string, name: string) {
  const length = name.split(" ").length;
  const all = text.trim().replace(/[.!?]+$/, "").split(/\s+/);
  for (let end = all.length; end >= length; end--) {
    const part = all.slice(end - length, end).join(" ").replace(/^["“‘']+|[.,!?;:"”’']+$/g, "");
    if (plain(part) === name) return part.charAt(0).toUpperCase() + part.slice(1);
  }
  return name.charAt(0).toUpperCase() + name.slice(1);
}

const yes = /^(?:(?:yes|yeah|yep|yup|correct|right|confirm|confirmed|ok|okay|sure|that's right|that's correct|that is right|that is correct|go ahead|send it|do it|please)(?: |$))+$/;
const no = /^(?:no|nope|nah|wrong|that's wrong|cancel|cancel it|cancel that|leave it|leave it alone|don't|do not|don't send it|do not send it|stop|never mind|nevermind|forget it|neither|none|none of them|none of those)(?: (?:no|thanks|thank you|please|don't|don't send it|cancel|that's wrong|it's wrong|forget it))*$/;
const asMessage = /^(?:no )?(?:just )?send (?:it|that|this) (?:as (?:a )?|to the )(?:message|prompt|agent)$/;
const ordinals: Record<string, number> = { first: 0, second: 1, third: 2, last: -1, one: 0, two: 1, three: 2 };
const nothing = new Set("no nope it's its it is i said say mean meant ticket tickets number the wrong sorry that's that should be make".split(" "));

const inPlace = new RegExp(`^(?:the )?${place}(?: one| ${chat})?$`);
const inOrder = /^(?:number |option )(one|two|three)$/;
const going = new RegExp(`^${go} `);
const insisting = /^(?:(?:no|yes|yeah|i said|i meant?|i want|it's|that's) )+/;

// choiceIn reads "the second one", said alone or as a place to go to. Going
// "back to the last chat" is to the one before.
function choiceIn(text: string, said: string): Answer | undefined {
  if (parseCommand(text)?.do === "back") return undefined;
  const which = said.replace(insisting, "").replace(politeStart, "").replace(going, "");
  const match = inPlace.exec(which) ?? inOrder.exec(which);
  return match ? { is: "choice", at: ordinals[match[1]] } : undefined;
}

// What an engine may write in place of the word.
const inDigits: Record<string, string> = { 1: "one", 2: "two", 3: "three", "1st": "first", "2nd": "second", "3rd": "third" };
const inPlaceAlone = /^(?:number |option )?(one|two|three)$/;

// placeIn reads an answer to "which chat?" as a place among those that were read
// out: "two" too, which would be a ticket's number in answer to anything else.
export function placeIn(text: string): number | undefined {
  const said = plain(text).split(" ").map(word => inDigits[word] ?? word).join(" ").replace(politeEnd, "");
  const choice = choiceIn(said, said);
  if (choice?.is === "choice") return choice.at;
  const alone = inPlaceAlone.exec(said.replace(insisting, "").replace(politeStart, ""));
  return alone ? ordinals[alone[1]] : undefined;
}

// nameSaid is what is left of an answer to "which chat?" without what people put
// round a name, as in "switch to the Mars chat, please".
export function nameSaid(text: string) {
  const command = parseCommand(text);
  if (command?.do === "switch") return command.to.kind === "ticket" ? command.to.id : command.to.name;
  return plain(text).replace(insisting, "").replace(politeStart, "").replace(politeEnd, "");
}

// choiceAmong reads "the second voice chat" once it was asked which of the
// voice chats is meant.
export function choiceAmong(text: string, name: string) {
  return parseAnswer(` ${plain(text)} `.replace(` ${plain(name)} `, " "));
}

// isOnlyChoice reports whether words mean nothing but one of several that were
// offered. "The second chat" with "switch to" may be a chat's name.
export function isOnlyChoice(text: string) {
  const command = parseCommand(text);
  return parseAnswer(text)?.is === "choice" && (!command || (command.do === "switch" && !!command.loose));
}

// Only one number that isn't being ruled out can be the right one.
function corrected(said: string): string | undefined {
  const kept = said.replace(/\bnot (?:ticket )?(?:number )?#?\d+\b/g, " ");
  const rest = kept.split(" ").filter(word => word && !nothing.has(word));
  return rest.length ? numberIn(rest.join(" ")) : undefined;
}

// parseAnswer is what an answer to a question says, if that is clear.
export function parseAnswer(text: string): Answer | undefined {
  const said = plain(text).replace(/ (?:please|thanks|thank you)$/, "");
  if (asMessage.test(said)) return { is: "message" };
  if (yes.test(said)) return { is: "yes" };
  if (no.test(said) || isDropping(text)) return { is: "no" };
  const choice = choiceIn(text, said);
  if (choice) return choice;
  const id = corrected(said);
  return id ? { is: "number", id } : undefined;
}

const skipped = new Set(["the", "a", "an", "my", "our", "chat", "conversation", "about", "for"]);

const lettered = (text: string) => text.normalize("NFKD").replace(/\p{M}/gu, "").toLowerCase().split(/[^\p{L}\p{N}]+/u).filter(Boolean);

const words = (text: string) => lettered(text).filter(word => !skipped.has(word));

// spoken is the words of a name, small ones too if it has no others: a chat may
// be called "A", and "Four" be heard as "for".
function spoken(text: string) {
  const all = words(text);
  return all.length ? all : lettered(text);
}

export interface Named {
  title: string;
  // Other words it goes by, such as its repository.
  also?: string;
}

// isCalled reports whether a name is all of its title, as it would be said.
export function isCalled(name: string, { title }: Named) {
  const said = spoken(name).join("");
  return !!said && spoken(title).join("") === said;
}

const heard = (text: string) => spoken(text).map(asHeard).join("");

// soundsCalled is isCalled for words that only sound the same, too.
export function soundsCalled(name: string, one: Named) {
  return isCalled(name, one) || (!!heard(name) && heard(one.title) === heard(name));
}

// isMistakable reports whether one name may be heard as the other, so that the
// page would have to ask, or go to the wrong chat.
export function isMistakable(name: string, one: Named) {
  const [said, title] = [spoken(name), spoken(one.title)];
  return soundsCalled(name, one) || alike(said.join(""), title.join("")) || (said.length === title.length && said.every((word, at) => alike(word, title[at])));
}

export const isLetter = (name: string) => /^\p{L}$/u.test(name);

// isSaidIn reports whether every word of a name is in some text.
export function isSaidIn(name: string, text: string) {
  const [wanted, has] = [words(name), lettered(text)];
  return wanted.length > 0 && wanted.every(word => has.includes(word));
}

export interface Found<T> {
  // These go by the name, and one is the answer. Otherwise some may have been
  // meant.
  clear: boolean;
  found: T[];
  // When it is clear, those that go by one that sounds the same.
  alike: T[];
}

// find looks for what goes by a name.
// loose: the name was said without "chat", so it may not be one at all. Only
// a chat's own name is clear, and one is near if it is all there, misheard
// perhaps, with one word more or less.
export function find<T extends Named>(name: string, all: T[], loose = false): Found<T> {
  const wanted = spoken(name);
  if (!wanted.length) return unclear([]);
  const called = all.filter(one => soundsCalled(name, one));
  const exact = called.filter(one => isCalled(name, one));
  if (exact.length) return { clear: true, found: exact, alike: called.filter(one => !exact.includes(one)) };
  if (loose) return unclear(called.length ? called : all.filter(({ title }) => near(wanted, spoken(title))));
  const scored = all.map(one => {
    const has = words(`${one.title} ${one.also ?? ""}`);
    const share = (same: (word: string, other: string) => boolean) => wanted.filter(word => has.some(other => same(word, other))).length / wanted.length;
    return { one, whole: share((word, other) => word === other) === 1, sounds: share(sameSound) === 1, misheard: share(alike) };
  });
  const whole = scored.filter(({ whole: is }) => is);
  if (whole.length) return { clear: true, found: whole.map(({ one }) => one), alike: scored.filter(({ whole: is, sounds }) => sounds && !is).map(({ one }) => one) };
  if (called.length) return unclear(called);
  // Words that may have been misheard count for a near name, never a clear one.
  const close = scored.filter(({ misheard }) => misheard >= 0.5).toSorted((a, b) => b.misheard - a.misheard);
  return unclear(close.map(({ one }) => one));
}

const unclear = <T>(found: T[]): Found<T> => ({ clear: false, found, alike: [] });

// Each word of the title stands for one that was said, at most.
function near(said: string[], title: string[]) {
  const left = [...title];
  const matched = said.filter(word => {
    const at = left.findIndex(other => alike(word, other));
    if (at >= 0) left.splice(at, 1);
    return at >= 0;
  }).length;
  return matched > 0 && said.length - matched + left.length <= 1;
}
