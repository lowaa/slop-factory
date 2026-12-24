import type { GetDashboardResponse as Snapshot } from "../../webapi/gen/slopbot/web/v1/web_pb";

const globalSources: Record<string, string> = {
  override: "workflow.enabled, set on this page", file: "workflow.enabled, from the config file", default: "workflow.enabled, not set",
};

// The precedence mirrors ticketsvc.NewWorkflow, which decides at filing:
// the primary repo's own default, then workflow.enabled. This only says
// in advance what that will be.
export function workflowDefaultFor(data: Snapshot, primary: string | undefined) {
  const repo = data.repositories.find(r => r.name === primary);
  if (repo?.workflowDefault !== undefined) {
    return { on: repo.workflowDefault, source: "repo " + repo.name + "'s own default" };
  }
  const global = data.workflowDefault;
  return { on: !!global?.on, source: globalSources[global?.source ?? "default"] ?? global?.source ?? "" };
}

export function workflowDefaultText(data: Snapshot, primary: string | undefined) {
  const { on, source } = workflowDefaultFor(data, primary);
  return (on ? "In" : "Out") + " · " + source;
}
