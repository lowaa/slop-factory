import type { DependentsFields } from "./dependents_decision";
import { TicketLink } from "./work";

const choices: Record<string, string> = {
  keep_blocked: "Leave them waiting",
  unblock: "Lift this blocker only",
  replace: "Wait on another ticket instead",
};

// What the unfinished tickets that wait on a cancelled one do: it goes on
// blocking them until someone says.
export function DependentsChoice({ waiting, value, update, settling }: {
  waiting: string[];
  value: DependentsFields;
  update: (change: Partial<DependentsFields>) => void;
  // For a ticket cancelled already, which leaves them waiting as it is.
  settling?: boolean;
}) {
  const offered = Object.entries(choices).filter(([choice]) => !settling || choice !== "keep_blocked");
  return (
    <fieldset>
      {!settling && <p>Unfinished tickets wait on this one, and a cancelled ticket still blocks: <Waiting ids={waiting} /></p>}
      <label>What the waiting tickets do
        <select required value={value.choice} onChange={e => update({ choice: e.target.value })}>
          <option value="">Choose</option>
          {offered.map(([choice, label]) => <option key={choice} value={choice}>{label}</option>)}
        </select>
      </label>
      {value.choice === "replace" && <label>Replacement ID
        <input required value={value.replaceWith} autoCapitalize="none" spellCheck={false}
          onChange={e => update({ replaceWith: e.target.value })} />
      </label>}
    </fieldset>
  );
}

export function Waiting({ ids }: { ids: string[] }) {
  return ids.map((id, i) => <span key={id}>{i > 0 && ", "}<TicketLink id={id} /></span>);
}
