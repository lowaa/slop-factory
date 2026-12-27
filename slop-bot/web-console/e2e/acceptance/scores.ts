// What the runs are scored with. All of it is arithmetic, so it has tests.

import { score, wordsOf as words } from "../../src/voice/setup_check/score.ts";

// isOf reports whether what was heard is of the sentence that was to be said,
// and not only somebody else's talk: half of its words are, or it has half of
// the sentence somewhere in it.
export function isOf(said: string[], heard: string) {
  const all = new Set(said.flatMap(words));
  const has = words(heard);
  if (!has.length) return false;
  const { words: length, wrong } = score(said, heard, true);
  return has.filter(word => all.has(word)).length * 2 >= has.length || wrong * 2 <= length;
}

export interface Utterance {
  speech: string;
  levelDb: number;
  doubt: string;
}

// utterances is what Slop Voice's log says of each, which is never its words.
export function utterances(log: string[]): Utterance[] {
  return log.flatMap(line => {
    const found = /an utterance was written down.* speech=(\S+) level_db=(\S+) doubt=(\S+)/.exec(line);
    return found ? [{ speech: found[1], levelDb: Number(found[2]), doubt: found[3] }] : [];
  });
}

// percentile is by nearest rank, so that it is a turn that happened.
export function percentile(values: number[], p: number) {
  const sorted = values.toSorted((a, b) => a - b);
  return sorted[Math.max(0, Math.ceil(sorted.length * p / 100) - 1)];
}

// samples reads the series of a scrape, by name and labels.
export function samples(scrape: string) {
  return new Map(scrape.split("\n").filter(l => l && !l.startsWith("#")).map(l => {
    const at = l.lastIndexOf(" ");
    return [l.slice(0, at), Number(l.slice(at + 1))];
  }));
}

// observed is each histogram's only new value between two scrapes. One with
// several is left out: which is which can't be told.
export function observed(before: Map<string, number>, after: Map<string, number>) {
  const found: Record<string, number> = {};
  for (const [series, count] of after) {
    const name = /^slop_voice_(\w+)_seconds_count(?:\{input="(\w+)"\})?$/.exec(series);
    if (!name || count - (before.get(series) ?? 0) !== 1) continue;
    const sum = series.replace("_count", "_sum");
    found[name[1]] = Math.round((after.get(sum)! - (before.get(sum) ?? 0)) * 1000);
  }
  return found;
}
