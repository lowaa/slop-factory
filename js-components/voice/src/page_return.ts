// onReturn calls back when the user comes back to the page, or the network
// does: a good time to try again at once. It returns what stops it.
export function onReturn(listener: () => void): () => void {
  const shown = () => { if (document.visibilityState === "visible") listener(); };
  globalThis.addEventListener("focus", listener);
  globalThis.addEventListener("online", shown);
  globalThis.addEventListener("pageshow", shown);
  document.addEventListener("visibilitychange", shown);
  return () => {
    globalThis.removeEventListener("focus", listener);
    globalThis.removeEventListener("online", shown);
    globalThis.removeEventListener("pageshow", shown);
    document.removeEventListener("visibilitychange", shown);
  };
}
