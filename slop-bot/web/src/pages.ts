// The daemon serves several web pages on this origin, and a landing page at
// / to choose between them. Its web API (at the origin's /api, not under
// /kanban/) says which are enabled and built; the kanban never guesses.
const LIST_PAGES = "/api/slopbot.web.v1.WebService/ListPages";

export const LANDING_PATH = "/";

// hasOtherPages is false whenever the answer is unknown, e.g. in Vite dev or
// against the mock server, which have no web API.
export async function hasOtherPages(): Promise<boolean> {
  try {
    const res = await fetch(LIST_PAGES, {
      method: "POST",
      headers: { "Content-Type": "application/json", "Connect-Protocol-Version": "1" },
      body: "{}",
    });
    if (!res.ok) return false;
    const body: unknown = await res.json();
    return typeof body === "object" && body !== null && "pages" in body &&
      Array.isArray(body.pages) && body.pages.length > 1;
  } catch {
    return false;
  }
}
