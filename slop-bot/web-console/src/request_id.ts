export function newRequestId() {
  // getRandomValues also works on explicitly configured HTTP listeners.
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), n => n.toString(16).padStart(2, "0")).join("");
}
