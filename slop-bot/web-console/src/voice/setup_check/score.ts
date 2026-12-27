// How near what was heard is to what was to be said. The acceptance rig scores
// its runs with this too.

export interface Score {
  words: number;
  wrong: number;
}

const fillers = new Set(["um", "uh", "ah", "er", "erm", "hmm", "mm"]);

/** @public The acceptance rig, which knip isn't told of, uses it too. */
export function wordsOf(text: string) {
  return text.toLowerCase().replaceAll("’", "'").replace(/[^a-z0-9' ]+/g, " ").split(" ").filter(w => w && !fillers.has(w));
}

// The fewest words to change, add or leave out. within: whatever was heard
// before and after counts for nothing.
function edits(said: string[], heard: string[], within = false) {
  let row = within ? Array<number>(heard.length + 1).fill(0) : [...Array(heard.length + 1).keys()];
  for (const [i, word] of said.entries()) {
    const next = [i + 1];
    for (const [j, other] of heard.entries()) next.push(Math.min(row[j + 1] + 1, next[j] + 1, row[j] + (word === other ? 0 : 1)));
    row = next;
  }
  return within ? Math.min(...row) : row[heard.length];
}

// score takes every way to write what was said, and counts the nearest.
export function score(said: string[], heard: string, within = false): Score {
  const all = said.map(way => ({ words: wordsOf(way).length, wrong: edits(wordsOf(way), wordsOf(heard), within) }));
  return all.reduce((best, next) => next.wrong < best.wrong ? next : best);
}
