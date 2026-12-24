export interface DependentsFields { choice: string; replaceWith: string }

export const undecided: DependentsFields = { choice: "", replaceWith: "" };

// The choice as the daemon takes it, for the waiting tickets the user saw: one
// that began to wait since is refused, not decided for unseen.
export function decision({ choice, replaceWith }: DependentsFields, waiting: string[]) {
  return { choice, replaceWith: choice === "replace" ? replaceWith.trim().replace(/^#/, "") : "", expect: waiting };
}
