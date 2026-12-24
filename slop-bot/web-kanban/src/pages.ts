import { api } from "./api";

// The daemon serves several web pages on this origin, and a landing page at /
// to choose between them.
export const LANDING_PATH = "/";

// hasOtherPages is false whenever the answer is unknown.
export async function hasOtherPages(): Promise<boolean> {
  try {
    return (await api.countPages()) > 1;
  } catch {
    return false;
  }
}
