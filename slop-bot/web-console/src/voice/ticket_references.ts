export interface Reference {
  id: string;
  // Said to be a ticket, where another number may be anything.
  named: boolean;
}

const number = /(?:\b([\p{L}]+)\s+(?:number\s+)?)?(#?)\b([1-9]\d{0,17})\b/gu;
const elsewhere = /^(?:prs?|pulls?|requests?|issues?)$/i;
const together = /^[\s,]*(?:(?:and|or|to|then)\s+)?$/i;

// ticketReferences finds the numbers in what was said that may be tickets',
// so that the user can be shown which. Issues and pull requests are GitHub's,
// and their numbers would find the wrong ticket.
export function ticketReferences(text: string): Reference[] {
  const found = new Map<string, Reference>();
  let last = { end: -1, kind: "" };
  for (const match of text.matchAll(number)) {
    const [whole, word = "", hash, id] = match;
    // "tickets 12, 13 and 14" are all tickets.
    const between = text.slice(last.end, match.index + whole.length - id.length - hash.length);
    const continues = last.end >= 0 && together.test(between);
    const kind = continues ? last.kind : elsewhere.test(word) ? "elsewhere" : /^tickets?$/i.test(word) || hash ? "ticket" : "";
    last = { end: match.index + whole.length, kind };
    if (kind !== "elsewhere") found.set(id, { id, named: kind === "ticket" || !!found.get(id)?.named });
  }
  return [...found.values()];
}
