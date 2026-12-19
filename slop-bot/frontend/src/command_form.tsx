import { useContext, useRef, useState, useSyncExternalStore, type ReactNode } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import { useQueryClient } from "@tanstack/react-query";
import Button from "@slop-factory/ui/button";
import { Connected, workKey } from "./queries";
import "./command_form.scss";

interface Draft<T> {
  value: T;
  revision?: string;
  requestId?: string;
  error?: string;
  pending?: boolean;
  unconfirmed?: boolean;
}

interface Props<T> {
  name: string;
  label: string;
  submit: string;
  revision?: string;
  initial: T;
  run: (value: T, requestId: string) => Promise<unknown>;
  children: (value: T, update: (change: Partial<T>) => void) => ReactNode;
  repeatable?: boolean;
  primary?: boolean;
}

function key() {
  // randomUUID needs a secure context. The opt-in HTTP listener may lack one.
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, "0")).join("");
}

export function Command<T>(props: Props<T>) {
  const trigger = useRef<HTMLDivElement>(null);
  const [open, setOpen] = useState(false);
  function close() {
    setOpen(false);
    if (trigger.current?.contains(document.activeElement)) trigger.current.querySelector("button")?.focus();
  }
  return (
    <div className="command" ref={trigger}>
      <Button variant={props.primary ? "primary" : "secondary"} aria-expanded={open}
        onClick={() => setOpen(!open)}>{props.label}</Button>
      {open && <Editor {...props} close={close} />}
    </div>
  );
}

function Editor<T>({ name, revision, initial, children, submit, run, repeatable, close }: Props<T> & {
  close: () => void;
}) {
  const connected = useContext(Connected);
  const cache = useQueryClient();
  const queryKey = ["draft", name];
  const [base] = useState<Draft<T>>({ value: initial, revision });
  // Controlled inputs need updates in the input event, before the query
  // observer's batched notifications. Keep drafts outside the work key.
  const draft = useSyncExternalStore(
    notify => cache.getQueryCache().subscribe(notify),
    () => cache.getQueryData<Draft<T>>(queryKey) ?? base,
  );
  const stale = revision !== draft.revision;
  const retry = repeatable && !!draft.requestId;
  function save(next: Draft<T>) {
    cache.setQueryData(queryKey, next);
  }
  function clear() {
    cache.removeQueries({ queryKey, exact: true });
    close();
  }
  async function send() {
    if (!connected || stale || draft.unconfirmed || cache.getQueryData<Draft<T>>(queryKey)?.pending) return;
    const requestId = draft.requestId ?? key();
    save({ ...draft, pending: true, requestId, error: undefined });
    try {
      await run(draft.value, requestId);
      clear();
    } catch (cause) {
      const error = ConnectError.from(cause);
      const ambiguous = [Code.Unavailable, Code.DeadlineExceeded, Code.Unknown, Code.Canceled, Code.Internal].includes(error.code);
      save({ ...draft, pending: false, unconfirmed: error.code === Code.AlreadyExists, requestId: ambiguous ? requestId : undefined,
        error: ambiguous ? "No confirmation. " + (repeatable ? "Retry this submission safely." : "Check the current state before submitting again.") : error.rawMessage });
    } finally {
      await cache.invalidateQueries({ queryKey: workKey });
    }
  }
  return (
    <form onSubmit={event => { event.preventDefault(); void send(); }}>
      <fieldset disabled={draft.pending || draft.unconfirmed || retry}>
        {children(draft.value, patch => save({ value: { ...draft.value, ...patch }, revision: draft.revision }))}
      </fieldset>
      {draft.error && <p role="alert">{draft.error}</p>}
      {stale && <p role="alert">Changed elsewhere. Copy any unsaved text, then discard and reopen to load the latest version.</p>}
      {!connected && <p>Waiting for a fresh connection…</p>}
      <div className="buttons">
        <Button type="submit" variant="primary" disabled={draft.pending || draft.unconfirmed || stale || !connected}>
          {draft.pending ? "Saving…" : retry ? "Retry submission" : submit}
        </Button>
        <Button disabled={draft.pending} onClick={clear}>Discard</Button>
      </div>
    </form>
  );
}
