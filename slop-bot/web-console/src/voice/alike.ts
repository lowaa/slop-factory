// alike reports whether two words may be one misheard as the other: one
// letter off, two in a long word, or spelled differently for the same sound.
// Short words are left alone, as most of them are a letter from another.
export function alike(a: string, b: string): boolean {
  if (sameSound(a, b)) return true;
  if (Math.min(a.length, b.length) < 3) return false;
  if (soundOf(a) === soundOf(b)) return true;
  return distance(a, b) <= (Math.min(a.length, b.length) >= 7 ? 2 : 1);
}

// The sound of an English word, roughly: its consonants, spelled one way.
const spellings: [RegExp, string][] = [
  [/ph/g, "f"], [/ck/g, "k"], [/qu/g, "kw"], [/c(?=[eiy])/g, "s"], [/c/g, "k"], [/z/g, "s"], [/x/g, "ks"],
  [/^wr/, "r"], [/^kn/, "n"], [/gh/g, ""], [/(.)\1+/g, "$1"],
];

function soundOf(word: string) {
  const spelled = spellings.reduce((text, [from, to]) => text.replace(from, to), word);
  return spelled.charAt(0) + spelled.slice(1).replace(/[aeiouy]/g, "");
}

// distance is how many letters must be changed, added or taken away.
function distance(a: string, b: string) {
  if (Math.abs(a.length - b.length) > 2) return Infinity;
  let row = Array.from({ length: b.length + 1 }, (_, i) => i);
  for (let i = 1; i <= a.length; i++) {
    const next = [i];
    for (let j = 1; j <= b.length; j++) next[j] = Math.min(row[j] + 1, next[j - 1] + 1, row[j - 1] + (a[i - 1] === b[j - 1] ? 0 : 1));
    row = next;
  }
  return row[b.length];
}

// Words that sound just the same, which an engine writes down either way: the
// letters that are words too, the numbers, and pairs likely in a name. alike
// finds most others by their consonants, but only as near.
const homophones = `b be bee|c see sea|d dee|e ee|f ef eff|g gee|h aitch|i eye aye|j jay|k kay|l el|m em|n en|o oh owe|p pea pee|q queue cue|r are our|s ess|t tea tee|u you ewe|v vee|x ex|y why|z zed zee
  |1 one won|2 two to too|3 three|4 four for fore|5 five|6 six|7 seven|8 eight ate|9 nine|10 ten
  |by buy bye|right write rite|new knew|know no|hear here|there their|week weak|mail male|sale sail|site sight cite|plain plane|road rode
  |son sun|sum some|wait weight|whole hole|meet meat|sweet suite|pair pear|root route|key quay|check cheque|serial cereal|base bass|cash cache|blue blew|red read`;

const sounds = new Map(homophones.split("|").flatMap(group => {
  const all = group.trim().split(" ");
  return all.map(word => [word, all[0]] as const);
}));

// asHeard writes words that sound the same in one way.
export const asHeard = (word: string) => sounds.get(word) ?? word;

export const sameSound = (a: string, b: string) => asHeard(a) === asHeard(b);
