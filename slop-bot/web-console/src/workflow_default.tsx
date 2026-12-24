import type { GetDashboardResponse as Snapshot } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { Command } from "./command_form";
import { management } from "./queries";
import "./deletion_safety.scss";
import "./github_words.scss";

function RepoDefaults({ data }: { data: Snapshot }) {
  const set = data.repositories.filter(r => r.workflowDefault !== undefined);
  return (
    <>
      <h3>Repository defaults</h3>
      <p>A repository can set its own default for new tickets you file with it as the primary (first) repository. A ticket's own choice still wins; repositories without one follow the switch above.</p>
      {set.length ? (
        <dl className="github-words">
          {set.map(r => (
            <div key={r.name}><dt>Repo {r.name}</dt><dd>{r.workflowDefault ? "On" : "Off"} <small>· config file</small></dd></div>
          ))}
        </dl>
      ) : <p>No repository sets its own default.</p>}
      <p>Only the config file sets these: <code>repos[].workflow.enabled</code>. Remove the key to follow the switch above again, then run <code>slop-bot config reload</code>. Existing tickets keep their place.</p>
    </>
  );
}

export function WorkflowDefault({ data }: { data: Snapshot }) {
  const expected = data.workflowDefault;
  if (!expected) return null;
  const { on, source } = expected;
  const state = (on ? "On" : "Off") + " · " + (source === "override" ? "overrides the config file" : source);
  return (
    <>
      <h2>Team workflow</h2>
      <p>Only you can change this. It is the default for new tickets the user files; an agent's ticket follows the ticket it was filed from, and existing tickets keep their kind and stage.</p>
      <Command label={"Workflow default for new tickets the user files · " + state} name="workflow.enabled" revision={String(on) + source}
        initial={{ on, reset: false }} submit="Apply"
        run={v => management.changeWorkflowDefault({ expected, on: v.reset ? undefined : v.on })}>
        {(v, set) => (
          <div className="deletion-safety">
            <p>On: new tickets the user files without an explicit workflow choice enter the team workflow.</p>
            <p>Off: new tickets the user files start outside the team workflow. A ticket the user explicitly puts in the workflow still uses its chart, and existing workflow tickets stay as they are.</p>
            <label><input type="checkbox" role="switch" checked={v.on} aria-checked={v.on} disabled={v.reset}
              onChange={e => set({ on: e.target.checked })} />Workflow default for new tickets the user files</label>
            {source === "override" && <label><input type="checkbox" checked={v.reset}
              onChange={e => set({ reset: e.target.checked })} />Put back the config file's value</label>}
          </div>
        )}
      </Command>
      <RepoDefaults data={data} />
    </>
  );
}
