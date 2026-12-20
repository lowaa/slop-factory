import { useRef, useState, useSyncExternalStore, type HTMLAttributes, type ComponentType, type KeyboardEvent } from "react";
import Button from "@slop-factory/ui/button";
import { ArrowUp, ListPlus, Square } from "lucide-react";
import { PromptAction, type Chat, type ChatHarness } from "../../webapi/gen/slopbot/web/v1/chat_pb";
import type { Entry } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { ConversationSpeech } from "./speech/conversation";
import { chatTarget } from "./speech/readout";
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
  reply?: Entry;
  voice?: { attention: number; status: string; decision?: string; ask?: bigint };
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

function promptTarget({ chat, draft, voice }: Props, label: string) {
  const { retry, inputs } = draft.snapshot();
  const action = retry ? "Retry " + Object.entries(PromptAction).find(([, id]) => id === retry.action)?.[0] : label;
  const turn = retry?.turnId ?? chat.turnId;
  const context = voice?.ask ? " with context for question " + voice.ask : "";
  const files = inputs.length ? ". Include " + inputs.length + " attached " + (inputs.length === 1 ? "file" : "files") : "";
  return action + " to " + chatTarget(chat) + (turn ? " turn " + turn : "") + context + " with full developer access" + files;
}

export function Composer(props: Props) {
  const { chat, draft, connected, continuation, refresh, tools: Tools, reply, voice } = props;
  const { text, busy, error, retry, inputs, dictated } = useSyncExternalStore(draft.subscribe, draft.snapshot);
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
    if (!dictated && !event.repeat && !continuation && !retry) send();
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
      {Tools && <Tools chat={chat} text={text} edit={draft.edit} disabled={!!busy} reply={reply?.text ?? ""} />}
      {voice && connected && <ConversationSpeech kind="message" {...voice} reply={reply}
        inputs={inputs}
        target={promptTarget(props, label)} text={text} dictated={dictated} disabled={cannotSend} busy={!!busy}
        dictate={draft.dictate} confirm={send} />}
      {dictated && (!voice || !connected) && <p>Return to a connected chat to review the dictated message.</p>}
      <Actions props={props} disabled={disabled} cannotSend={cannotSend} send={send} />
    </div>
  );
}

function Actions({ props, disabled, cannotSend, send }: {
  props: Props; disabled: boolean; cannotSend: boolean; send: () => void;
}) {
  const { chat, draft, queueLimit, refresh, continuation } = props;
  const { busy, retry, dictated } = draft.snapshot();
  const { label } = delivery(props);
  return (
    <div className="composer-actions">
      <Picker draft={draft} disabled={!!busy} />
      {chat.live ? (
        <>
          <output>Working · {chat.queued.length}/{queueLimit} queued</output>
          <Stop key={chat.turnId} chat={chat} refresh={refresh} />
          {chat.canSteer && !dictated && !retry && (
            <Button disabled={disabled} onClick={() => void draft.send(PromptAction.STEER, chat.turnId, refresh, props.context)}>Steer</Button>
          )}
        </>
      ) : <small>{continuation || retry ? "Review before sending" : "Shift + Enter for a new line"}</small>}
      {!dictated && <Button variant="primary" disabled={cannotSend} onClick={send}>
        {chat.live ? <ListPlus size={18} aria-hidden /> : <ArrowUp size={18} aria-hidden />}
        {actionLabel(busy, !!retry, label)}
      </Button>}
    </div>
  );
}
