import type { GetDashboardResponse as Snapshot } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { Command } from "./command_form";
import { management } from "./queries";
import "./deletion_safety.scss";

// What each setting guards, said both ways: the switch's effect has to be
// clear before the user turns off a guard on deleting for good.
const guards: Record<string, { label: string; on: string; off: string }> = {
  "ticketing.safe_linked_ticket_deletion": {
    label: "Safe linked ticket deletion",
    on: "On: deleting a ticket that other tickets wait on is refused.",
    off: "Turning it off lets that delete through: the waiting tickets lose it as a blocker, and their agents are told.",
  },
  "ticketing.safe_github_backed_ticket_deletion": {
    label: "Safe GitHub-backed ticket deletion",
    on: "On: deleting a GitHub issue's ticket is refused. Close the issue on GitHub instead.",
    off: "Turning it off deletes slop-bot's copy only. The issue stays on GitHub, and the next sync that sees it change imports it again under the same id, with a fresh history.",
  },
};

export function DeletionSafety({ data }: { data: Snapshot }) {
  if (!data.deletion.length) return null;
  return (
    <>
      <h2>Safe deletion</h2>
      <p>Only you can change these. A switch here overrides the config file until you put it back.</p>
      {data.deletion.map(expected => {
        const { key, on, source } = expected;
        const guard = guards[key];
        if (!guard) return null;
        const state = (on ? "On" : "Off") + " · " + (source === "override" ? "overrides the config file" : source);
        return (
          <Command key={key} label={guard.label + " · " + state} name={key} revision={String(on) + source}
            initial={{ on, reset: false }} submit="Apply"
            run={v => management.changeDeletionSafety({ expected, on: v.reset ? undefined : v.on })}>
            {(v, set) => (
              <div className="deletion-safety">
                <p>{guard.on}</p>
                <p>{guard.off}</p>
                <label><input type="checkbox" role="switch" checked={v.on} aria-checked={v.on} disabled={v.reset}
                  onChange={e => set({ on: e.target.checked })} />{guard.label}</label>
                {source === "override" && <label><input type="checkbox" checked={v.reset}
                  onChange={e => set({ reset: e.target.checked })} />Put back the config file's value</label>}
              </div>
            )}
          </Command>
        );
      })}
    </>
  );
}
