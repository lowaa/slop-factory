// What the page says aloud, as far as its microphone may hear it. aside: it is
// the page's word on what it did with the user's words, which nobody says back.
// filler: it only fills a silence, so whoever says it is the page. news: it tells
// of what is held.
export interface Aloud {
  text: string;
  aside?: boolean;
  filler?: boolean;
  news?: boolean;
  // Its last words, where it told the user what to say. Once it is over, only those can
  // still be heard: whoever then says what they were told to isn't its echo.
  last?: string;
}

const plain = (text: string) => text.toLowerCase().replace(/['’]/g, "").split(/[^\p{L}\p{N}]+/u).filter(Boolean);

// "Cleared" may be heard as "clear".
const same = (a: string, b: string) => a === b || (Math.min(a.length, b.length) > 4 && (a.startsWith(b) || b.startsWith(a)));

// isEcho reports whether what was heard may be what the page was saying. An
// aside is known by most of its words, as "one" may be heard as "1".
export function isEcho(heard: string, { text, aside }: Aloud) {
  const words = plain(heard);
  const said = plain(text);
  const known = words.filter(word => said.some(other => same(word, other))).length;
  return words.length > 0 && (aside ? known > words.length / 2 : known === words.length);
}
