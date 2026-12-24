// What a view was last drawn from, as text, to redraw it only when that
// changes. JSON has no form for a message's 64-bit numbers.
export function signatureOf(value: unknown): string {
  return JSON.stringify(value, (_, part: unknown) => (typeof part === "bigint" ? `${part}n` : part));
}
