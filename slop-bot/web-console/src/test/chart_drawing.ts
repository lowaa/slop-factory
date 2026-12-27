import { ignored, type Happening, type Regions, type Statechart } from "../voice/chart/statechart";
import { groupBy, type Taken } from "./explore";

const condition = ({ move, index }: Taken) => move.when?.name ?? (index ? "otherwise" : "");
const label = (one: Taken) => condition(one) ? `${one.event} [${condition(one)}]` : one.event;

const leads = (one: Taken) => `${label(one)} --> ${one.move.to}`;

// drawing is a region in Mermaid. What does the same in every other state is drawn
// once, from "any state", and what stays where it is only stands in the table.
function drawing(starts: string, states: string[], moves: Taken[]) {
  const leading = moves.filter(({ move }) => move.to !== undefined);
  const same = groupBy(leading, leads);
  const isEverywhere = (one: Taken) => states.every(state => state === one.move.to || same.get(leads(one))!.some(other => other.state === state));
  const arrows = groupBy(leading, one => `${isEverywhere(one) ? "any" : one.state} --> ${one.move.to}`);
  return [
    "stateDiagram-v2",
    ...(leading.some(isEverywhere) ? ['  state "any state" as any'] : []),
    `  [*] --> ${starts}`,
    ...[...arrows].map(([arrow, all]) => `  ${arrow}: ${[...new Set(all.map(label))].join(", ")}`),
  ].join("\n");
}

function table(moves: Taken[]) {
  const rows = moves.map(one => `| ${one.state} | ${one.event} | ${condition(one)} | ${one.move.to ?? ""} | ${[...one.effects].join(", ")} |`);
  return ["| In | At | If | Goes to | Does |", "|---|---|---|---|---|", ...rows].join("\n");
}

// describeChart is the whole chart in words and pictures, from the chart itself.
export function describeChart<R extends Regions<E>, C extends object, E extends Happening, F extends object>(chart: Statechart<R, C, E, F>, moves: Taken[]) {
  const silent = chart.everywhere().filter(where => chart.moves(where) === ignored);
  return Object.entries(chart.regions).map(([name, { starts, states }]) => {
    const own = moves.filter(({ region }) => region === name);
    const nothing = Object.keys(states).map(state => `- ${state}: ${silent.filter(where => where.region === name && where.state === state).map(({ event }) => event).join(", ") || "nothing"}`);
    return [`## ${name}`, "```mermaid\n" + drawing(starts, Object.keys(states), own) + "\n```", table(own), "Ignored on purpose:", nothing.join("\n")].join("\n\n");
  }).join("\n\n");
}
