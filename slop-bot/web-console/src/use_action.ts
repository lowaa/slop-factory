import { createContext, useContext, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { workKey } from "./queries";
import { newRequestId, submitCommand } from "./request_id";

type Command = (requestId: string) => Promise<unknown>;
interface Attempt {
  key: string;
  outcome: string;
  run: Command;
  requestId: string;
}

type Feedback = { text: string; retry?: Attempt; blocked?: boolean };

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
      const problem = await submitCommand(attempt.run, attempt.requestId, true);
      if (!problem) {
        edit(attempt.key, "");
        setFeedback({ text: attempt.outcome });
      } else {
        setFeedback({ text: problem.text, retry: problem.retry ? attempt : undefined, blocked: problem.blocked });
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
  const disabled = pending || !!feedback?.retry || !!feedback?.blocked;
  function act(outcome: string, run: Command) {
    if (disabled) return;
    const requestId = newRequestId();
    void send({ key, outcome, run, requestId }, () => cache.invalidateQueries({ queryKey: workKey }));
  }
  return { text: drafts[key] ?? "", edit: (value: string) => edit(key, value), disabled, submit: act };
}
