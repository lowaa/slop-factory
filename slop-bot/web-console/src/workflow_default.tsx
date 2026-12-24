import type { GetDashboardResponse as Snapshot } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { Command } from "./command_form";
import { management } from "./queries";
import "./deletion_safety.scss";

export function WorkflowDefault({ data }: { data: Snapshot }) {
  const expected = data.workflowDefault;
  if (!expected) return null;
  const { on, source } = expected;
  const state = (on ? "On" : "Off") + " · " + (source === "override" ? "overrides the config file" : source);
  return (
    <>
      <h2>Team workflow</h2>
      <p>Only you can change this. It applies to newly filed tickets; existing tickets keep their kind and stage.</p>
      <Command label={"Workflow default for new tickets · " + state} name="workflow.enabled" revision={String(on) + source}
        initial={{ on, reset: false }} submit="Apply"
        run={v => management.changeWorkflowDefault({ expected, on: v.reset ? undefined : v.on })}>
        {(v, set) => (
          <div className="deletion-safety">
            <p>On: new tickets filed without an explicit workflow choice enter the team workflow.</p>
            <p>Off: new tickets start outside the team workflow. A ticket explicitly put in the workflow still uses its chart, and existing workflow tickets stay as they are.</p>
            <label><input type="checkbox" role="switch" checked={v.on} aria-checked={v.on} disabled={v.reset}
              onChange={e => set({ on: e.target.checked })} />Workflow default for new tickets</label>
            {source === "override" && <label><input type="checkbox" checked={v.reset}
              onChange={e => set({ reset: e.target.checked })} />Put back the config file's value</label>}
          </div>
        )}
      </Command>
    </>
  );
}
