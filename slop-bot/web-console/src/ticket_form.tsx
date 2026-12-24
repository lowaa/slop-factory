import { Link, useNavigate } from "@slop-factory/router";
import type { GetDashboardResponse as Snapshot, GetTicketResponse, Spec, Ticket } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { Command } from "./command_form";
import { DependentsChoice } from "./dependents";
import { decision, undecided } from "./dependents_decision";
import { management } from "./queries";
import { useRoute } from "./routes";
import { Sharing } from "./sharing";
import { When } from "./work";
import { workflowDefaultText } from "./workflow_choice";

type Choice = Pick<Spec, "harness" | "model" | "effort">;
const defaults: Choice = { harness: "", model: "", effort: "" };

function Hold({ data, harness, background }: { data: Snapshot; harness: string; background: boolean }) {
  const limit = data.limits.find(l => l.harness === harness && (l.held || (background && l.backgroundHeld)));
  if (!limit) return null;
  return <small>{harness} · {limit.held ? "Plan hold" : "Background hold"} {limit.lapsesAt && <>until <When at={limit.lapsesAt} /></>}</small>;
}

function AgentFields({ data, value, background, update, move }: {
  data: Snapshot; value: Choice; background: boolean; update: (spec: Choice) => void; move?: boolean;
}) {
  const selected = data.harnesses.find(h => value.harness ? h.name === value.harness : h.isDefault);
  return (
    <>
      <label>Harness
        <select required={move} value={value.harness} onChange={e => update({ ...defaults, harness: e.target.value })}>
          <option value="">{move ? "Choose a destination" : "Automatic"}</option>
          {value.harness && !selected && <option disabled value={value.harness}>{value.harness} · unavailable</option>}
          {data.harnesses.map(h => <option key={h.name} value={h.name} disabled={!h.loaded}>
            {h.name}{h.isDefault && " · default"}{!h.loaded && " · unavailable"}
          </option>)}
        </select>
      </label>
      {selected && (!move || value.harness) && <Hold data={data} harness={selected.name} background={background} />}
      <label>Model
        <input value={value.model} placeholder={selected?.model || "Harness default"}
          onChange={e => update({ ...value, model: e.target.value })} />
      </label>
      <label>Effort
        {selected?.efforts.length ? (
          <select value={value.effort} onChange={e => update({ ...value, effort: e.target.value })}>
            <option value="">Harness default</option>
            {selected.efforts.map(level => <option key={level}>{level}</option>)}
          </select>
        ) : <input value={value.effort} placeholder="Harness default" onChange={e => update({ ...value, effort: e.target.value })} />}
      </label>
    </>
  );
}

const needsText = (t?: Ticket) => t?.needs.join(", ") ?? "";

function initial(detail?: GetTicketResponse) {
  const t = detail?.ticket;
  return {
    title: t?.title ?? "", body: detail?.body ?? "", status: t?.status ?? "preparing",
    repos: t?.repos ?? [], spec: t?.spec ?? defaults, autoMerge: !!t?.autoMerge,
    background: !!t?.background, needs: needsText(t), assign: false, blockers: "", dependents: undecided,
    workflow: "default" as "default" | "in" | "out",
  };
}

type Fields = ReturnType<typeof initial>;

const words = (text: string) => text.split(/[\s,]+/).filter(Boolean);

function maskedSpec(spec?: Choice) {
  return spec && [spec.harness, spec.model, spec.effort].some(field => field.includes("[redacted]"));
}

// The unfinished tickets that saving would leave waiting on a cancelled one.
function heldUp(status: string, detail?: GetTicketResponse) {
  if (status !== "cancelled" || detail?.ticket?.status === "cancelled") return [];
  return detail?.blocks.filter(b => b.status !== "done" && b.status !== "cancelled").map(b => b.id) ?? [];
}

function patch(value: Fields, ticket: Ticket, detail: GetTicketResponse) {
  const { title, status, repos, spec, autoMerge, background } = value;
  const needs = words(value.needs);
  const waiting = heldUp(status, detail);
  return {
    id: ticket.id, version: ticket.version,
    title: title === ticket.title ? undefined : title,
    body: value.body === detail.body ? undefined : value.body,
    status: status === ticket.status ? undefined : status,
    dependents: waiting.length ? decision(value.dependents, waiting) : undefined,
    repos: JSON.stringify(repos) === JSON.stringify(ticket.repos) ? undefined : { names: repos },
    spec: maskedSpec(ticket.spec) || (spec.harness === ticket.spec?.harness
      && spec.model === ticket.spec.model && spec.effort === ticket.spec.effort) ? undefined : spec,
    autoMerge: autoMerge === ticket.autoMerge ? undefined : autoMerge,
    background: background === ticket.background ? undefined : background,
    needs: needs.join() === ticket.needs.join() ? undefined : { labels: needs },
  };
}

function Repos({ data, names, select }: { data: Snapshot; names: string[]; select: (names: string[]) => void }) {
  if (names.some(name => name.includes("[redacted]"))) return <small>Edit masked repositories using the CLI.</small>;
  const choices = new Set([...data.repositories.map(r => r.name), ...names]);
  if (!choices.size) return null;
  return (
    <fieldset>
      <legend>Repositories · first selection is primary</legend>
      {[...choices].map(name => (
        <label key={name}>
          <input type="checkbox" checked={names.includes(name)}
            onChange={e => select(e.target.checked ? [...names, name] : names.filter(n => n !== name))} />
          {name}{name === names[0] && " · primary"}
        </label>
      ))}
    </fieldset>
  );
}

export function TicketForm({ data, detail }: { data: Snapshot; detail?: GetTicketResponse }) {
  const t = detail?.ticket;
  const maskedTitle = t?.title.includes("[redacted]");
  const maskedBody = detail?.body.includes("[redacted]");
  const navigate = useNavigate();
  const { scope } = useRoute();
  async function save(value: Fields, requestId: string) {
    if (detail && t) {
      await management.editTicket(patch(value, t, detail));
      return;
    }
    const { blockers, needs, workflow, dependents: _, ...fields } = value;
    const result = await management.createTicket({
      ...fields, requestId, needs: words(needs), blockedOn: words(blockers),
      workflow: workflow === "default" ? undefined : workflow === "in",
    });
    void navigate({ to: "/", search: { ...scope, ticket: result.id } });
  }
  return (
    <Command label={t ? "Edit ticket" : "New ticket"} primary name={t ? "edit/" + t.id : "create"}
      initial={initial(detail)} revision={t?.version} run={save} repeatable={!t} submit={t ? "Save changes" : "Create ticket"}>
      {(value, set) => {
        const waiting = heldUp(value.status, detail);
        return <div className="ticket-fields">
          <label>Title<input required value={value.title} disabled={maskedTitle}
            onChange={e => set({ title: e.target.value })} /></label>
          <label>Description<textarea rows={5} value={value.body} disabled={maskedBody}
            onChange={e => set({ body: e.target.value })} /></label>
          {(maskedTitle || maskedBody) && <small>Edit masked text using the CLI.</small>}
          <label>Status
            <select value={value.status} onChange={e => set({ status: e.target.value })}>
              {(t && detail ? [t.status, ...detail.transitions] : ["preparing", "open"]).map(status =>
                <option key={status} value={status}>{status.replaceAll("_", " ")}</option>)}
            </select>
          </label>
          {waiting.length > 0 && <DependentsChoice waiting={waiting} value={value.dependents}
            update={change => set({ dependents: { ...value.dependents, ...change } })} />}
          <Repos data={data} names={value.repos} select={repos => set({ repos })} />
          {t && <small>Changing repositories doesn't move the ticket into or out of the team workflow.</small>}
          {detail?.agents.length ? <small>Use handover to change the running agent.</small>
            : <fieldset disabled={maskedSpec(t?.spec)} className="agent-fields">
              {maskedSpec(t?.spec) && <small>Edit masked agent settings using the CLI.</small>}
              <AgentFields data={data} value={value.spec} background={value.background} update={spec => set({ spec })} />
            </fieldset>}
          <label>Needs<input placeholder="Any host" value={value.needs} autoCapitalize="none" spellCheck={false}
            onChange={e => set({ needs: e.target.value })} />
            <small>What a host must provide, such as “gpu”, or “host:name” for one host. Separate with commas.</small></label>
          {!t && (
            <>
              <label>Blocker IDs<input placeholder="Separate IDs with commas" value={value.blockers}
                onChange={e => set({ blockers: e.target.value })} /></label>
              <label>Team workflow
                <select value={value.workflow} onChange={e => set({ workflow: e.target.value === "in" ? "in" : e.target.value === "out" ? "out" : "default" })}>
                  <option value="default">Default: {workflowDefaultText(data, value.repos[0])}</option>
                  <option value="in">In the workflow</option>
                  <option value="out">Out of the workflow</option>
                </select>
                <small>Applies to the ticket you file only, and is fixed when you file it. The default comes from the primary repository, then the Settings page; an explicit choice wins either way, and an agent's ticket follows the ticket it was filed from.</small></label>
              <label><input type="checkbox" checked={value.assign} onChange={e => set({ assign: e.target.checked })} />
                Assign to me and schedule</label>
            </>
          )}
          <label><input type="checkbox" checked={value.background} disabled={t?.urgent}
            onChange={e => set({ background: e.target.checked })} />Background work</label>
          <label><input type="checkbox" checked={value.autoMerge} onChange={e => set({ autoMerge: e.target.checked })} />
            Allow auto-merge after checks</label>
        </div>;
      }}
    </Command>
  );
}

export function TicketActions({ data, detail, ticket }: { data: Snapshot; detail: GetTicketResponse; ticket: Ticket }) {
  const { id, version, background } = ticket;
  const agent = detail.agents[0];
  return (
    <>
      {ticket.status === "discussion" && <p>Resolve this discussion in <Link to="/" search={{ view: "attention" }}>Needs attention</Link>.</p>}
      {ticket.spec?.harness && <Hold data={data} harness={ticket.spec.harness} background={background} />}
      <TicketForm data={data} detail={detail} />
      {ticket.assignee.includes("[redacted]") ? <small>Edit masked assignment using the CLI.</small> : (
        <Command label="Assignment" name={"assign/" + id} revision={version} initial={{ assignee: ticket.assignee }}
          submit="Save assignment" run={({ assignee }) => management.assignTicket({ id, version, assignee: assignee.trim() })}>
          {(value, set) => <label>Assignee<input value={value.assignee} onChange={e => set({ assignee: e.target.value })} />
            <small>Enter “me” to schedule, a username to assign, or clear to unassign.</small></label>}
        </Command>
      )}
      <Command label="Dependencies" revision={JSON.stringify(detail.allBlockers.map(b => b.id))} name={"dependencies/" + id} initial={{ blocker: "", remove: false }}
        submit="Apply dependency" run={value => management.changeBlocker({ id, ...value })}>
        {(value, set) => (
          <>
            <label>Action<select value={value.remove ? "remove" : "add"} onChange={e => set({ remove: e.target.value === "remove", blocker: "" })}>
              <option value="add">Add blocker</option>
              <option value="remove" disabled={!detail.allBlockers.length}>Remove blocker</option>
            </select></label>
            <label>Blocker ID
              {value.remove ? <select required value={value.blocker} onChange={e => set({ blocker: e.target.value })}>
                <option value="">Choose blocker</option>
                {detail.allBlockers.map(b => <option key={b.id} value={b.id}>#{b.id} {b.title}</option>)}
              </select> : <input required value={value.blocker} onChange={e => set({ blocker: e.target.value })} />}
            </label>
          </>
        )}
      </Command>
      {agent && (
        <Command label="Hand over agent" name={"move/" + id} revision={version + "/" + agent.id}
          initial={defaults} submit="Start handover" run={spec => management.moveTicket({ id, version, agent: agent.id, spec })}>
          {(value, set) => (
            <>
              <p>Stop {agent.id} and let a new agent continue with its worktrees and handover notes.</p>
              <AgentFields move data={data} value={value} update={set} background={background} />
            </>
          )}
        </Command>
      )}
      <Sharing ticket={ticket} />
      <Command label="Add comment" name={"comment/" + id} initial={{ body: "" }} submit="Post comment" repeatable
        run={({ body }, requestId) => management.commentTicket({ id, body, requestId })}>
        {(value, set) => <label>Comment<textarea required rows={4} value={value.body} onChange={e => set({ body: e.target.value })} /></label>}
      </Command>
    </>
  );
}
