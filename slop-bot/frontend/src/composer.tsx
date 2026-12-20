import { useRef, useState, useSyncExternalStore, type HTMLAttributes, type ComponentType, type KeyboardEvent } from "react";
import Button from "@slop-factory/ui/button";
import { ArrowUp, ListPlus, Square } from "lucide-react";
import { PromptAction, type Chat, type ChatHarness } from "../../webapi/gen/slopbot/web/v1/chat_pb";
import { chats, timeoutMs } from "./chat_api";
import type { Draft } from "./chat_draft";
import { Capability } from "./capability";
import { Inputs, Picker } from "./file_picker";
import "./composer.scss";

export interface ComposerTools {
  chat: Chat;
  text: string;
  edit: (text: string) => void;
  reply: string;
  disabled: boolean;
}

interface Props {
  chat: Chat;
  draft: Draft;
  context?: string;
  harness?: ChatHarness;
  connected: boolean;
  continuation: boolean;
  refresh: () => void;
  queueLimit: number;
  tools?: ComponentType<ComposerTools>;
  reply?: string;
}

function Stop({ chat, refresh }: Pick<Props, "chat" | "refresh">) {
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  async function stop() {
    setBusy(true);
    try {
      await chats.stopTurn({ id: chat.id, turnId: chat.turnId }, { timeoutMs });
    } catch {
      setFailed(true);
      refresh();
    } finally {
      setBusy(false);
    }
  }
  return (
    <>
      <Button disabled={busy || !chat.turnId} variant="danger" onClick={() => void stop()}>
        <Square size={14} aria-hidden />Stop
      </Button>
      {failed && <span role="alert">Couldn’t confirm stop. Check the turn.</span>}
    </>
  );
}

function delivery({ chat, continuation, queueLimit }: Props) {
  if (continuation) return { action: PromptAction.CONTINUE, label: "Continue", blocked: false };
  if (!chat.live) return { action: PromptAction.SEND, label: "Send", blocked: false };
  return { action: PromptAction.QUEUE, label: "Queue", blocked: !chat.turnId || chat.queued.length >= queueLimit };
}

function actionLabel(busy: boolean | undefined, retry: boolean, label: string) {
  if (busy) return "Sending…";
  return retry ? "Retry" : label;
}

function fileEvents(draft: Draft): HTMLAttributes<HTMLDivElement> {
  return {
    onDragOver: event => { if (event.dataTransfer.types.includes("Files")) event.preventDefault(); },
    onDrop: event => {
      if (!(event.target instanceof Node && event.currentTarget.contains(event.target)) || !event.dataTransfer.files.length) return;
      event.preventDefault();
      draft.add(event.dataTransfer.files);
    },
    onPaste: event => {
      if (!(event.target instanceof Node && event.currentTarget.contains(event.target)) || !event.clipboardData.files.length) return;
      event.preventDefault();
      draft.add(event.clipboardData.files);
    },
  };
}

export function Composer(props: Props) {
  const { chat, draft, connected, continuation, refresh, queueLimit, tools: Tools, reply = "" } = props;
  const { text, busy, error, retry, inputs } = useSyncExternalStore(draft.subscribe, draft.snapshot);
  const composing = useRef(false);
  const { action, label, blocked } = delivery(props);
  const disabled = !connected || !draft.ready();
  const cannotSend = disabled || (!retry && blocked);
  function send() {
    if (!cannotSend) void draft.send(action, chat.live ? chat.turnId : 0n, refresh, props.context);
  }
  function key(event: KeyboardEvent<HTMLTextAreaElement>) {
    if (event.key !== "Enter" || event.shiftKey || composing.current || event.nativeEvent.isComposing || event.keyCode === 229) return;
    event.preventDefault();
    // A session restart or an uncertain delivery always needs a deliberate choice.
    if (!event.repeat && !continuation && !retry) send();
  }

  return (
    <div className="composer" {...fileEvents(draft)}>
      {!!inputs.length && <>
        <Inputs draft={draft} inputs={inputs} disabled={!!busy} />
        <Capability harness={props.harness} />
      </>}
      {continuation && <output>Provider session unavailable. Continue starts a new session with a limited excerpt of saved history. Check for partial work first.</output>}
      {error && <p role="alert">{error}</p>}
      <textarea aria-label="Message" placeholder="Message the orchestrator" rows={2} value={text}
        readOnly={busy} onChange={event => draft.edit(event.target.value)} onKeyDown={key}
        onCompositionStart={() => { composing.current = true; }} onCompositionEnd={() => { composing.current = false; }} />
      {Tools && <Tools chat={chat} text={text} edit={draft.edit} disabled={!!busy} reply={reply} />}
      <div className="composer-actions">
        <Picker draft={draft} disabled={!!busy} />
        {chat.live ? (
          <>
            <output>Working · {chat.queued.length}/{queueLimit} queued</output>
            <Stop key={chat.turnId} chat={chat} refresh={refresh} />
            {chat.canSteer && !retry && (
              <Button disabled={disabled} onClick={() => void draft.send(PromptAction.STEER, chat.turnId, refresh, props.context)}>Steer</Button>
            )}
          </>
        ) : <small>{continuation || retry ? "Review before sending" : "Shift + Enter for a new line"}</small>}
        <Button variant="primary" disabled={cannotSend} onClick={send}>
          {chat.live ? <ListPlus size={18} aria-hidden /> : <ArrowUp size={18} aria-hidden />}
          {actionLabel(busy, !!retry, label)}
        </Button>
      </div>
    </div>
  );
}
