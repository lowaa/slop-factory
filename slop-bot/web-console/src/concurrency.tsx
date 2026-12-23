import type { GetDashboardResponse as Snapshot } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { Command } from "./command_form";
import { management } from "./queries";

const limits: Record<string, string> = {
  "concurrency.max_active": "Active agents",
  "concurrency.urgent.max_active": "Urgent agents",
  "concurrency.max_live": "Live agents",
};

export function Concurrency({ data }: { data: Snapshot }) {
  if (!data.concurrency.length) return null;
  return (
    <>
      <h2>Concurrency</h2>
      <p>Limits apply to new starts. Raising a limit can start queued work immediately.</p>
      {data.concurrency.map(expected => {
        const { key, value, source } = expected;
        const label = limits[key];
        if (value === "0" && key === "concurrency.urgent.max_active") return <p key={key}>Urgent pool disabled</p>;
        return (
          <Command key={key} label={label + " · " + value + " · " + source} name={key} revision={value + source}
            initial={{ limit: value, reset: false }} submit="Apply limit"
            run={v => management.changeConcurrency({ expected, value: v.reset ? undefined : Number(v.limit) })}>
            {(v, set) => (
              <>
                <label>{label}<input type="number" min={1} required disabled={v.reset} value={v.limit}
                  onChange={e => set({ limit: e.target.value })} /></label>
                {source === "override" && <label><input type="checkbox" checked={v.reset}
                  onChange={e => set({ reset: e.target.checked })} />Reset override</label>}
              </>
            )}
          </Command>
        );
      })}
    </>
  );
}
