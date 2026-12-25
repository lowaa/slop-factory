import { Code, ConnectError } from "@connectrpc/connect";

export function newRequestId() {
  // getRandomValues also works on explicitly configured HTTP listeners.
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), n => n.toString(16).padStart(2, "0")).join("");
}

// What a failed command means for the user and its request ID, read the same
// way on every form and page.
export interface Failure {
  // The text the user sees.
  text: string;
  // Send the same request ID on the next attempt: the daemon may have applied
  // it, and only the same ID can check or finish it. True for every unknown
  // outcome, repeatable or not.
  keep: boolean;
  // Offer to retry this same request now; only a repeatable command does.
  retry: boolean;
  // The daemon may already hold this submission: block another until the user
  // has checked and discarded.
  blocked: boolean;
}

// Under these codes the daemon never gave a definite outcome, so the command
// may or may not have been applied.
const unknownOutcome = new Set([Code.Unavailable, Code.DeadlineExceeded, Code.Unknown, Code.Canceled, Code.Internal]);

// Fallback wording for a refusal whose daemon message names no reason.
const refused: Partial<Record<Code, string>> = {
  [Code.InvalidArgument]: "Check the input and try again.",
  [Code.NotFound]: "This is no longer available. Refresh and try again.",
  [Code.PermissionDenied]: "This is not permitted.",
  [Code.ResourceExhausted]: "All turns or queue slots are busy. Try again later.",
  [Code.FailedPrecondition]: "This changed elsewhere. Refresh and try again.",
  [Code.Aborted]: "This changed elsewhere. Refresh and try again.",
  [Code.OutOfRange]: "That page is out of range. Refresh and try again.",
  [Code.Unimplemented]: "The server is too old for this. Nothing was saved.",
};

// The one reading of a failed command: what the user is told and what happens
// to the request ID next. A refusal's own message is shown; an unknown outcome
// never is, because the daemon's words describe a definite result.
export function failure(cause: unknown, repeatable: boolean): Failure {
  const { code, rawMessage } = ConnectError.from(cause);
  if (code === Code.AlreadyExists) {
    return { text: rawMessage || "The daemon may already have this. Check before submitting again.", keep: false, retry: false, blocked: true };
  }
  if (unknownOutcome.has(code)) {
    return {
      text: repeatable ? "Outcome unknown. Retry the same request to check." : "Outcome unknown. Check the current state before submitting again.",
      keep: true,
      retry: repeatable,
      blocked: false,
    };
  }
  return { text: rawMessage || refused[code] || "Request refused. Check the current state and try again.", keep: false, retry: false, blocked: false };
}

// The one submission path for a command, shared by every form and the
// attention page's actions: run it under its request ID and classify the
// failure once.
export async function submitCommand(run: (requestId: string) => Promise<unknown>, requestId: string, repeatable: boolean): Promise<Failure | undefined> {
  try {
    await run(requestId);
    return undefined;
  } catch (cause) {
    return failure(cause, repeatable);
  }
}
