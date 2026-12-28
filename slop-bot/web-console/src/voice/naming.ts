import { alike } from "./alike";
import { isButton } from "./buttons";
import { asksForHelp } from "./help";
import { isCalled, isMistakable, isNumber, parseAnswer, parseCommand, type Named } from "./phrases";
import { spokenOrder } from "./spoken_order";

// How a chat is named after what was first asked in it, so that it can be asked
// for aloud. Names come from a model or from the words themselves, and all of
// them have to pass here.

const mostWords = 3;
const longest = 30;

const list = (words: string) => words.trim().split(/\s+/);

// Words that don't say what something is about: small ones, those of asking,
// of greeting and of trying out a microphone.
const plain = new Set(list(`
  a an the this that these those it its itself he him his she her hers they them their theirs we us our ours you your yours i me my mine myself
  one ones someone somebody something anyone anybody anything everyone everything nothing nobody none other others another each every all any some both either neither
  who whom whose which what when where why how whether if then than because so but and or nor not no yes yeah yep nope of off on in into onto out over under up down to from for with without within
  by at as about above below after before between during through until till since against across around along near per via towards upon
  is am are was were be been being do does did doing done don doesn didn isn aren wasn weren won wouldn couldn shouldn haven hasn hadn ain ll ve re
  has have had having can could will would shall should may might must ought let lets im ive id
  there here now just only also too very really quite rather much many more most less least few lot lots bit little enough again still already yet even ever never always often sometimes maybe perhaps
  tell explain describe show give get got getting help helping find finding look looking see check checking make making made take taking put go going gone come coming know knowing think thinking thought
  want wanted wants need needs needed like likes liked say saying said talk talking speak speaking ask asking asked answer question questions wonder wondering mean means meant try trying tried
  work working works start starting started stop stopping stopped continue keep use using used please thanks thank sorry could write read list plan planning summarise summarize summary compare
  suggest recommend figure sort decide consider learn understand happen happens happened happening worth possible able sure able different difference same
  good bad better best great nice fine well okay ok right wrong quick quickly new old big small first second third last next previous
  thing things stuff way ways kind kinds type sort sorts example examples idea ideas details detail information info facts fact sentence sentences word words paragraph minute minutes moment today tonight tomorrow yesterday
  um uh er erm hmm ah oh hey hi hello hiya howdy greetings morning afternoon evening night goodbye bye cheers welcome test tests testing check hear hearing heard listen listening mic microphone chat conversation
`));
const dates = new Set(list(`monday tuesday wednesday thursday friday saturday sunday january february march april june july august september october november december`));

const isTelling = (word: string) => word.length > 1 && /^\p{L}+$/u.test(word) && !plain.has(word) && !dates.has(word) && !isNumber(word);

// Without marks on letters, and with "Mars's" as "Mars".
const simplified = (text: string) => text.normalize("NFKC").replace(/[’‘]/g, "'").replace(/'s\b/gi, "");

const lower = (text: string) => text.toLowerCase();

// runsOf is the telling words of a text, in runs that nothing comes between.
function runsOf(text: string) {
  const runs: string[][] = [[]];
  for (const part of simplified(text).split(/(\P{L}+)/u)) {
    if (isTelling(lower(part))) {
      if (!runs.flat().some(word => lower(word) === lower(part))) runs.at(-1)!.push(part);
    } else if (part !== " " && runs.at(-1)!.length) runs.push([]);
  }
  return runs.filter(run => run.length > 0);
}

// saysWhat reports whether a text has anything to name a chat by. A greeting
// hasn't.
export const saysWhat = (text: string) => runsOf(text).length > 0;

// ownWords is names made of the first telling words of a text, the plainest
// first. Each after it has another word, for when that one is taken.
export function ownWords(text: string): string[] {
  const runs = runsOf(text);
  if (!runs.length) return [];
  const first = runs[0].slice(0, mostWords);
  const rest = runs.flat().filter(word => !first.includes(word));
  const longer = first.length < mostWords ? rest.map(word => first.concat(word)) : [];
  return [first, ...longer, ...runs.slice(1)].map(words => words.slice(0, mostWords).join(" "));
}

// tidied is a name without what a model puts round it.
function tidied(name: string) {
  const words = simplified(name).replace(/^\s*\d+[.)]\s+/, "").replace(/^[^\p{L}\p{N}]+|[^\p{L}\p{N}]+$/gu, "").split(/\s+/);
  while (words.length > 1 && /^(?:an?|the)$/i.test(words[0])) words.shift();
  const all = words.join(" ");
  return all.charAt(0).toUpperCase() + all.slice(1);
}

// isAskedForBy reports whether asking for a chat by this name is understood as
// that, and the name by itself as nothing else.
function isAskedForBy(name: string) {
  const asked = [`Switch to the ${name} chat`, `Switch to ${name}`].map(parseCommand);
  return !parseAnswer(name) && !spokenOrder(name) && !isButton(name) && !asksForHelp(name) &&
    asked.every(command => command?.do === "switch" && command.to.kind === "name" && isCalled(command.to.name, { title: name }));
}

// isPlain reports whether a name is a few words that anyone can say.
function isPlain(name: string) {
  const words = lower(name).split(" ");
  return name.length <= longest && words.length <= mostWords && words.every(word => /^\p{L}+$/u.test(word) && !dates.has(word) && !isNumber(word)) &&
    words.some(isTelling) && isAskedForBy(name);
}

const isSameWord = (a: string, b: string) => alike(a, b) || (Math.min(a.length, b.length) >= 4 && (a.startsWith(b.slice(0, 4)) || b.startsWith(a.slice(0, 4))));

// isFrom reports whether a name has something to do with the text. A model may
// have been led elsewhere by it.
function isFrom(name: string, text: string) {
  const told = runsOf(text).flat().map(lower);
  return lower(name).split(" ").some(word => isTelling(word) && told.some(other => isSameWord(word, other)));
}

// nameFrom is the first of the suggestions that will do for a chat that began
// with text, or else of the text's own words.
export function nameFrom(suggested: string[], text: string, others: Named[]): string | undefined {
  return [...suggested.map(tidied).filter(name => isFrom(name, text)), ...ownWords(text).map(tidied)]
    .find(name => isPlain(name) && !others.some(other => isMistakable(name, other)));
}

// takenNear is the names that a model should keep away from, as far as they
// are ones to give it: those with a word of the text.
export function takenNear(text: string, others: Named[]): string[] {
  const told = runsOf(text).flat().map(lower);
  return others.map(({ title }) => title)
    .filter(title => /^[\p{L}\p{N}]+(?: [\p{L}\p{N}]+){0,3}$/u.test(title) && title.length <= 40 && lower(title).split(" ").some(word => told.some(other => isSameWord(word, other))))
    .slice(0, 20);
}
