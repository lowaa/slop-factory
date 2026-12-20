import { useEffect, useRef, useState } from "react";
import Button from "@slop-factory/ui/button";
import type { connectTerminal } from "./terminal";
import "./terminal_dialog.scss";

export type Mode = "join" | "handover";
type Session = Awaited<ReturnType<typeof connectTerminal>>;

function useViewport() {
  const dialog = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const node = dialog.current!;
    const view = window.visualViewport;
    function adjust() {
      if (!view) return;
      node.style.height = view.height + "px";
      node.style.top = view.offsetTop + "px";
    }
    node.showModal();
    adjust();
    view?.addEventListener("resize", adjust);
    view?.addEventListener("scroll", adjust);
    return () => {
      node.close();
      view?.removeEventListener("resize", adjust);
      view?.removeEventListener("scroll", adjust);
    };
  }, []);
  return dialog;
}

interface Props {
  agent: string;
  mode: Mode;
  finish: (message: string) => void;
}

function useTerminal({ agent, mode, finish }: Props) {
  const host = useRef<HTMLDivElement>(null);
  const session = useRef<Session>(undefined);
  const [status, setStatus] = useState("Connecting…");
  const [size, setSize] = useState("");
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    function end(message: string) {
      controller.abort();
      session.current = undefined;
      finish(message);
    }
    const disconnect = () => end("Disconnected. Input won’t be replayed.");
    window.addEventListener("pagehide", disconnect, { signal });
    window.addEventListener("offline", disconnect, { signal });
    async function open() {
      try {
        const { connectTerminal } = await import("./terminal");
        if (signal.aborted) return;
        const connection = await connectTerminal({
          agent, mode, signal, host: host.current!, finish: end, status: setStatus, size: setSize,
        });
        if (!signal.aborted) session.current = connection;
      } catch {
        if (!signal.aborted) end("Could not connect to the terminal.");
      }
    }
    void open();
    return () => controller.abort();
  }, [agent, mode, finish]);

  return { host, session, status, size };
}

export function TerminalDialog(props: Props) {
  const dialog = useViewport();
  const { host, session, status, size } = useTerminal(props);
  const [draft, edit] = useState<string>();
  const field = useRef<HTMLTextAreaElement>(null);
  const [returning, setReturning] = useState(false);
  const active = !!size && !returning;
  const composing = draft !== undefined;
  useEffect(() => {
    if (composing) field.current?.focus();
  }, [composing]);
  function detach() {
    if (returning) {
      props.finish("Hand-back unconfirmed. Check who has control.");
      return;
    }
    setReturning(true);
    if (session.current) session.current.detach();
    else props.finish("Attachment cancelled.");
  }

  return (
    <dialog ref={dialog} className="terminal-dialog" aria-label={"Terminal for " + props.agent}
      onCancel={event => {
        event.preventDefault();
        if (composing) edit(undefined);
        else if (!host.current?.contains(document.activeElement)) detach();
      }}>
      <div className="terminal-tools">
        <strong>{props.agent}</strong>
        <output>{status}</output>
        <span>{size}</span>
        <Button onClick={detach}>
          {returning ? "Close without confirmation" : size ? "Detach and hand back" : "Cancel"}
        </Button>
      </div>
      <div className="terminal-screen" ref={host} inert={!active || draft !== undefined}
        onPasteCapture={event => {
          event.preventDefault();
          event.stopPropagation();
          edit(event.clipboardData.getData("text/plain"));
        }}
        onDropCapture={event => event.preventDefault()} />
      {active && (draft === undefined ?
        <div className="terminal-tools">
          <Button onClick={() => session.current?.focus()}>Keyboard</Button>
          <Button onClick={() => edit("")}>Type or paste</Button>
          <Button onClick={() => session.current?.input("\x1b")}>Esc</Button>
          <Button onClick={() => session.current?.input("\t")}>Tab</Button>
          <Button onClick={() => session.current?.input("\r")}>Enter</Button>
        </div> :
        <Paste draft={draft} field={field} edit={edit} send={() => {
          session.current?.input(draft);
          edit(undefined);
        }} />)}
    </dialog>
  );
}

export function Paste({ draft, edit, send, field }: {
  draft: string; edit: (value?: string) => void; send: () => void; field: React.RefObject<HTMLTextAreaElement | null>;
}) {
  const safe = !/[\p{Cc}\p{Zl}\p{Zp}\p{Bidi_Control}]/u.test(draft) && new TextEncoder().encode(draft).length <= 16384;
  return (
    <div className="terminal-tools">
      <label>Review one line. Keystrokes can trigger actions immediately.
        <textarea ref={field} rows={2} value={draft} onChange={event => edit(event.target.value)} spellCheck={false} />
      </label>
      {!safe && <span role="alert">Remove line breaks or control characters and keep under 16 KiB.</span>}
      <Button onClick={() => edit(undefined)}>Cancel</Button>
      <Button variant="primary" disabled={!draft || !safe} onClick={send}>Send without Enter</Button>
    </div>
  );
}
