import { expect, it } from "vitest";
import { ticketReferences } from "./ticket_references";

const read = (text: string) => ticketReferences(text).map(({ id, named }) => id + (named ? "!" : ""));

it.each([
  ["Merge ticket 234.", ["234!"]],
  ["Merge tickets 12, 13 and 14 now", ["12!", "13!", "14!"]],
  ["Close ticket number 9 and #10", ["9!", "10!"]],
  ["Merge 234", ["234"]],
  ["Merge pull request 80 for ticket 7", ["7!"]],
  ["Close PRs 80 and 81, then issue number 4", []],
  ["Wait 5 minutes, then merge ticket 5", ["5!"]],
  ["Version v2 of 0 and 007", []],
  ["Nothing to see", []],
])("%s", (text, want) => { expect(read(text)).toEqual(want); });
