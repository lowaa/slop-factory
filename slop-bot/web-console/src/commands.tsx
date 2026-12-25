import { useContext, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import Button from "@slop-factory/ui/button";
import { workKey } from "./queries";
import { Commands, useCommands } from "./use_action";

// Keep the original request available even if a live refresh removes
// the card or the developer navigates away while a response is in flight.
export function CommandProvider({ children }: { children: ReactNode }) {
  const commands = useCommands();
  return <Commands value={commands}>{children}</Commands>;
}

export function CommandFeedback() {
  const { feedback, pending, send, setFeedback } = useContext(Commands)!;
  const cache = useQueryClient();
  const retry = feedback?.retry;
  return (
    <output className="confirmation">
      {feedback?.text}
      {retry && <>
        <small>Pending request · {retry.key}</small>
        <Button disabled={pending} onClick={() => void send(retry, () => cache.invalidateQueries({ queryKey: workKey }))}>
          Retry same request
        </Button>
        <Button disabled={pending} onClick={() => setFeedback(undefined)}>Stop retrying</Button>
      </>}
      {feedback?.blocked && <Button disabled={pending} onClick={() => setFeedback(undefined)}>Dismiss</Button>}
    </output>
  );
}
