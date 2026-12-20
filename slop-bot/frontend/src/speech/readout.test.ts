import { expect, it } from "vitest";
import { busy } from "../test/fixtures";
import { running } from "../test/chat";
import { command, decisionText, prose, statusText } from "./readout";

it("reads concise or full prose without code, credentials, URLs or tool output", () => {
  const text = [
    "Build passed. Two checks remain.", "~~~sh", "echo sample", "~~~", "    indented command",
    "Use `sample`.", "Tool: Shell", "$ cat sample", "token: example", "https://example.invalid",
    "Authorization: Bearer example", "api_key=example", "Next step is review.", "```", "unfinished",
  ].join("\n");
  expect(prose(text, false)).toBe("Build passed.");
  expect(prose(text)).toBe("Build passed. Two checks remain. Next step is review.");
});

it("does not silently omit or substitute a decision option", () => {
  const q = busy.questions[0];
  const ticket = busy.queue[0];
  expect(decisionText({ q, ticket })).toContain("Include drafts? Options. Yes. No.");
  expect(decisionText({ q: { ...q, options: ["Yes", "password: example"] }, ticket }))
    .toBe("Ticket 7, question 5. Review the details on screen.");
});

it("scopes status to the repository and omits worker-supplied progress text", () => {
  const scope = { ...running.scope!, kind: "repository", target: "demo" };
  const status = statusText({ ...running, scope }, { ...busy, queue: [...busy.queue, { ...busy.queue[0], repos: [] }] });
  expect(status).toBe("repository demo chat 7. Working. 1 ticket in scope. 1 item needs attention overall.");
});

it("only stages an explicitly addressed draft, never a choice inferred from a bare sound", () => {
  for (const text of ["A", "Hey", "answer hey!", "answer A.", "yes", "answer yes", "confirm", "message Blue"]) {
    expect(command(text, "answer")).toEqual({});
  }
  expect(command("Answer Dark Blue.", "answer")).toEqual({ draft: "Dark Blue." });
  expect(command("message Check progress", "message")).toEqual({ draft: "Check progress" });
});
