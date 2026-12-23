import { useContext, useEffect, useRef, useState } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import { useQueryClient } from "@tanstack/react-query";
import Button from "@slop-factory/ui/button";
import type { PreviewRetentionResponse, RetentionGroup } from "../../webapi/gen/slopbot/web/v1/retention_pb";
import { Connected, dashboard, retention } from "./queries";
import "./retention.scss";

type Action = "purge" | "enable" | "disable";
const labels = {
  purge: "Delete permanently", enable: "Enable automatic cleanup", disable: "Pause automatic cleanup",
};

function Records({ items }: { items: RetentionGroup[] }) {
  const [offset, move] = useState(0);
  const end = Math.min(offset + 50, items.length);
  return (
    <>
      {items.length > 50 && <div className="buttons">
        <Button disabled={!offset} onClick={() => move(offset - 50)}>Previous</Button>
        <output>{offset + 1}–{end} of {items.length}</output>
        <Button disabled={end === items.length} onClick={() => move(end)}>Next</Button>
      </div>}
      <ul>
        {items.slice(offset, end).map(group => (
          <li key={group.id}>
            <strong>{group.id === "events" ? "System events" : group.id.includes(":") ? group.id.replace(":", " #") : "Ticket #" + group.id}</strong>
            {" · "}{group.status}
            {group.hold && <> · Kept ({group.hold})</>}
            {group.deadline && <div>{group.early ? "Early deletion · " : ""}Expiry {new Date(group.deadline).toLocaleString()}</div>}
            <small>{Object.entries(group.records).filter(([, n]) => n > 0n)
              .map(([name, n]) => n.toLocaleString() + " " + name.replaceAll("_", " ")).join(" · ")}</small>
          </li>
        ))}
      </ul>
    </>
  );
}

export function Review({ plan, automaticScope, busy, close, confirm }: {
  plan: PreviewRetentionResponse;
  automaticScope: boolean;
  busy: boolean;
  close: () => void;
  confirm: (action: Action, early: boolean) => void;
}) {
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => { heading.current?.focus(); }, []);
  const [action, choose] = useState<Action>();
  const selected = plan.groups.filter(g => !g.hold);
  const kept = plan.groups.filter(g => g.hold);
  const early = action === "purge" && selected.some(g => g.early);
  return (
    <div className="retention-review">
      <h3 tabIndex={-1} ref={heading}>Preview · {selected.length} selected</h3>
      <p>Automatic cleanup is {plan.automatic ? "on" : "off"}. Standalone chats and private uploads use {plan.defaultWindow}.
        {" "}Tickets and their history use {plan.linkedWindow}. An existing transcript can extend this.</p>
      {selected.length > 0 ? <Records items={selected} /> : <p>No matching records can be deleted.</p>}
      {kept.length > 0 && <details open={!selected.length}><summary>Kept · {kept.length}</summary><Records items={kept} /></details>}
      {action ? (
        <Confirmation action={action} early={early} busy={busy} close={close} confirm={confirm} />
      ) : (
        <div className="buttons">
          <Button onClick={close}>Cancel</Button>
          {automaticScope && <Button onClick={() => choose(plan.automatic ? "disable" : "enable")}>
            {plan.automatic ? "Review pause" : "Review automatic cleanup"}</Button>}
          {!!selected.length && <Button variant="danger" onClick={() => choose("purge")}>Review deletion</Button>}
        </div>
      )}
    </div>
  );
}

export function Retention() {
  const [kind, select] = useState("expired");
  const [plan, show] = useState<PreviewRetentionResponse>();
  const [busy, setBusy] = useState(false);
  const [message, announce] = useState("");
  const cache = useQueryClient();
  const connected = useContext(Connected);
  const form = useRef<HTMLFormElement>(null);
  const returning = useRef(false);
  useEffect(() => {
    if (returning.current && !plan && !busy) {
      returning.current = false;
      form.current?.querySelector<HTMLButtonElement>("button[type=submit]")?.focus();
    }
  }, [plan, busy]);
  function close() {
    show(undefined);
    returning.current = true;
  }

  async function inspect(data: FormData) {
    setBusy(true);
    announce("");
    try {
      const id = data.get("id");
      show(await retention.previewRetention({ kind, id: typeof id === "string" ? id : "", days: Number(data.get("days")) }));
    } catch {
      announce("Couldn’t load the preview. Check your selection and connection.");
    } finally {
      setBusy(false);
    }
  }

  async function confirm(action: Action, confirmEarly: boolean) {
    if (!plan || busy) return;
    setBusy(true);
    try {
      await retention.confirmRetention({ action, token: plan.token, confirmEarly });
      announce(action === "purge" ? "Local records deleted." : action === "enable" ? "Automatic cleanup enabled." : "Automatic cleanup paused.");
      await cache.invalidateQueries({ queryKey: dashboard.queryKey });
    } catch (error) {
      announce(ConnectError.from(error).code === Code.FailedPrecondition ?
        "Preview changed or expired. Review a fresh preview." : "Couldn’t confirm the result. Check a fresh preview before retrying.");
    } finally {
      setBusy(false);
      close();
    }
  }

  return (
    <section className="command retention" aria-labelledby="retention-title">
      <h2 id="retention-title">Local data retention</h2>
      <p>Preview local history before deleting it or enabling hourly cleanup. External issues, provider histories,
        manual handovers and live worktrees stay untouched.</p>
      <p>The default is 90 days. Set retention.default in the configuration file and restart to change it.
        Zero keeps records forever. Pinned chats and active work are protected.</p>
      <form ref={form} onSubmit={event => { event.preventDefault(); if (!plan && !busy) void inspect(new FormData(event.currentTarget)); }}>
        <fieldset disabled={busy || !!plan}>
          <label>Preview scope
            <select value={kind} onChange={e => { select(e.target.value); announce(""); }}>
              <option value="expired">Configured expiry</option>
              <option value="ticket">One ticket and linked history</option>
              <option value="conversation">One conversation</option>
              <option value="age">By age</option>
            </select>
          </label>
          {kind === "age" && <label>Minimum age in days<input required type="number" name="days" min={1} max={106751} /></label>}
          {(kind === "ticket" || kind === "conversation") &&
            <label>{kind === "ticket" ? "Ticket ID" : "Conversation ID"}<input key={kind} required name="id" inputMode="numeric" pattern="[1-9][0-9]*" /></label>}
        </fieldset>
        <div className="buttons">
          <Button type="submit" disabled={!connected || busy || !!plan}>Preview retention</Button>
        </div>
        {plan && <Review plan={plan} automaticScope={kind === "expired"} busy={busy} close={close}
          confirm={(action, early) => void confirm(action, early)} />}
        <output>{busy ? "Working…" : message}</output>
      </form>
    </section>
  );
}

function Confirmation({ action, early, busy, close, confirm }: {
  action: Action;
  early: boolean;
  busy: boolean;
  close: () => void;
  confirm: (action: Action, early: boolean) => void;
}) {
  const connected = useContext(Connected);
  const [accepted, accept] = useState(false);
  const warning = useRef<HTMLDivElement>(null);
  useEffect(() => { warning.current?.focus(); }, []);
  return (
    <div tabIndex={-1} ref={warning}>
      {action === "enable" && <p role="alert">Hourly cleanup permanently deletes expired records, including eligible history shown here. Future records expire under this policy too.</p>}
      {action === "disable" && <p>Pause linked cleanup. Unlinked system events still expire on their own schedule.</p>}
      {action === "purge" && <p role="alert">Permanently delete all selected local history and files across every page? This cannot be undone.</p>}
      {early && <label><input type="checkbox" checked={accepted} onChange={e => accept(e.target.checked)} />
        I understand that deleting before the retention deadline is irreversible.</label>}
      <div className="buttons">
        <Button disabled={busy} onClick={close}>Cancel</Button>
        <Button variant={action === "disable" ? "secondary" : "danger"} disabled={busy || !connected || (early && !accepted)}
          onClick={() => confirm(action, early)}>{labels[action]}</Button>
      </div>
    </div>
  );
}
