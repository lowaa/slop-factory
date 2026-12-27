import { newRequestId } from "./request_id";
import { useLayoutEffect, useRef, useState, type FormEvent } from "react";
import { useRouter } from "@slop-factory/router";
import Button from "@slop-factory/ui/button";
import type { GetChatOptionsResponse, ChatHarness } from "../../webapi/gen/slopbot/web/v1/chat_pb";
import type { Ticket } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { newChat } from "./voice/wording";
import { chats, formText, problem, timeoutMs } from "./chat_api";

type Options = GetChatOptionsResponse;

interface NewChatProps {
  options: Options;
  tickets: Ticket[];
  subject?: string;
  ask?: string;
  // Where the new conversation opens.
  view?: "chat" | "voice";
}

function ScopeFields({ options, tickets, subject }: NewChatProps) {
  const [kind, select] = useState(subject ? "ticket" : "global");
  const [target, setTarget] = useState(subject ?? "");
  const [repo, setRepo] = useState("");
  const ticket = tickets.find(t => t.id === target);
  const repos = options.repositories.filter(name => !ticket || ticket.repos.includes(name));
  return (
    <>
      {subject ? <input type="hidden" name="kind" value="ticket" /> : <label>Scope
        <select name="kind" value={kind} onChange={event => { select(event.target.value); setTarget(""); setRepo(""); }}>
          <option value="global">Global</option>
          <option value="repository">Repository</option>
          <option value="ticket">Ticket</option>
        </select>
      </label>}
      {kind === "ticket" && (
        <label>Ticket ID
          <input name="ticket" readOnly={!!subject} list={subject ? undefined : "chat-tickets"} required value={target}
            onChange={event => { setTarget(event.target.value); setRepo(""); }} />
          {!subject && <datalist id="chat-tickets">{tickets.map(t => <option value={t.id} key={t.id}>{t.title}</option>)}</datalist>}
        </label>
      )}
      <label>{kind === "repository" ? "Repository" : "Working directory"}
        <select name="repository" required={kind === "repository"} value={repo} onChange={event => setRepo(event.target.value)}>
          <option value="">{kind === "repository" ? "Choose repository" : "Workspace root"}</option>
          {repos.map(name => <option key={name}>{name}</option>)}
        </select>
      </label>
      {kind === "ticket" && repo && (
        <label>Checkout
          <select name="checkout">
            <option value="root">Repository root</option>
            <option value="worktree">Existing ticket worktree</option>
          </select>
        </label>
      )}
    </>
  );
}

function ModelFields({ harness }: { harness: ChatHarness }) {
  return (
    <>
      <label>Model<input name="model" placeholder={harness.defaultModel || "Harness default"} maxLength={256} /></label>
      <label>Effort
        {harness.efforts.length ? (
          <select name="effort">
            <option value="">Harness default</option>
            {harness.efforts.map(level => <option key={level}>{level}</option>)}
          </select>
        ) : <input name="effort" placeholder="Model-specific (optional)" maxLength={32} />}
      </label>
      <small>{harness.turnScopedSteer ? "Steer is best effort during a running turn." : "During a turn, you can queue a follow-up. Steering is unavailable."}</small>
    </>
  );
}

function creation(form: HTMLFormElement, view: "chat" | "voice") {
  const data = new FormData(form);
  const get = (name: string) => formText(data, name);
  const kind = get("kind");
  const repository = get("repository");
  const target = kind === "repository" ? repository : get("ticket");
  // The Voice page names it after what is asked in it.
  const unnamed = view === "voice" && kind === "global" && !get("title").trim();
  return {
    scope: { kind, target },
    unnamed,
    title: unnamed ? newChat : get("title") || (kind === "ticket" ? "Ticket #" + target : target || "Global chat"),
    settings: {
      harness: get("harness"), effort: get("effort"), model: get("model"), mode: get("mode"),
      repository, ticketWorktree: get("checkout") === "worktree",
    },
  };
}

function useCreate({ ask, subject, view = "chat" }: Pick<NewChatProps, "ask" | "subject" | "view">) {
  const router = useRouter();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const attempt = useRef({ input: "", key: "" });
  const mounted = useRef(false);
  useLayoutEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    const values = creation(event.currentTarget, view);
    const input = JSON.stringify(values);
    if (attempt.current.input !== input) attempt.current = { input, key: newRequestId() };
    setBusy(true);
    try {
      const result = await chats.createChat({ ...values, requestId: attempt.current.key }, { timeoutMs });
      if (mounted.current && result.chat) {
        await router.navigate({ to: "/", search: { view, ask, subject, chat: String(result.chat.id) }, replace: true });
      }
    } catch (reason) {
      setError(problem(reason));
    } finally {
      setBusy(false);
    }
  }
  return { busy, error, submit };
}

export function NewChat({ options, tickets, subject, ask, view }: NewChatProps) {
  const [name, choose] = useState(options.defaultHarness);
  const current = options.harnesses.find(h => h.name === name);
  const { busy, error, submit } = useCreate({ ask, subject, view });
  return (
    <form className="chat-form" onSubmit={event => void submit(event)}>
      <h2>New conversation</h2>
      <p>Both modes have full developer access. Management asks the model to coordinate work. Scope and mode don’t restrict tools or files.</p>
      <fieldset disabled={busy}>
        <label>Title<input name="title" placeholder={view === "voice" ? "Optional" : "Use scope name"} maxLength={512} /></label>
        <ScopeFields options={options} tickets={tickets} subject={subject} />
        <label>Mode
          <select name="mode">
            <option value="developer">Developer</option>
            <option value="management">Management</option>
          </select>
        </label>
        <label>Harness
          <select name="harness" value={name} onChange={event => choose(event.target.value)}>
            {options.harnesses.map(h => <option value={h.name} key={h.name}>{h.name}{!h.available && " (unavailable)"}</option>)}
          </select>
        </label>
        {current && <ModelFields key={name} harness={current} />}
        {!current?.available && <p role="alert">Choose an available RPC harness to start a conversation.</p>}
        {error && <p role="alert">{error}</p>}
        <Button type="submit" variant="primary" disabled={!current?.available}>{busy ? "Creating…" : "Create conversation"}</Button>
      </fieldset>
    </form>
  );
}
