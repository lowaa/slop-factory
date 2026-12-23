import { createContext, useContext, useRef, useState } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import { useQueryClient } from "@tanstack/react-query";
import { workKey } from "./queries";

type Command = (requestId: string) => Promise<unknown>;
interface Attempt {
  key: string;
  outcome: string;
  run: Command;
  requestId: string;
}

type Feedback = { text: string; retry?: Attempt };

export function useCommands() {
  const [drafts, setDrafts] = useState<Record<string, string>>({});
  const [feedback, setFeedback] = useState<Feedback>();
  const [pending, setPending] = useState(false);
  const sending = useRef(false);

  function edit(key: string, text: string) {
    setDrafts(values => ({ ...values, [key]: text }));
  }

  async function send(attempt: Attempt, refresh: () => Promise<void>) {
    if (sending.current) return;
    sending.current = true;
    setPending(true);
    setFeedback({ text: "Sending…" });
    try {
      await attempt.run(attempt.requestId);
      edit(attempt.key, "");
      setFeedback({ text: attempt.outcome });
    } catch (error) {
      const code = ConnectError.from(error).code;
      if (code === Code.FailedPrecondition || code === Code.Aborted) {
        setFeedback({ text: "This item changed or was already handled. Check the refreshed list." });
      } else if (code === Code.Unimplemented) {
        setFeedback({ text: "The ticket server is too old for this. Nothing was saved. Upgrade it first." });
      } else if (code === Code.InvalidArgument || code === Code.ResourceExhausted) {
        setFeedback({ text: "Request rejected. Check the text and its length." });
      } else {
        setFeedback({ text: "Outcome unknown. Retry the same request to check.", retry: attempt });
      }
    } finally {
      await refresh();
      sending.current = false;
      setPending(false);
    }
  }

  return { drafts, edit, feedback, setFeedback, pending, send };
}

export const Commands = createContext<ReturnType<typeof useCommands> | null>(null);

export function useAction(key: string) {
  const { drafts, edit, feedback, pending, send } = useContext(Commands)!;
  const cache = useQueryClient();
  const disabled = pending || !!feedback?.retry;
  function submit(outcome: string, run: Command) {
    if (disabled) return;
    const requestId = crypto.getRandomValues(new Uint8Array(16)).join("-");
    void send({ key, outcome, run, requestId }, () => cache.invalidateQueries({ queryKey: workKey }));
  }
  return { text: drafts[key] ?? "", edit: (value: string) => edit(key, value), disabled, submit };
}
