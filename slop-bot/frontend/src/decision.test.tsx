import { expect, it, vi, onTestFinished } from "vitest";
import { QueryClientProvider } from "@tanstack/react-query";
import { Connected, client, createCache, dashboard } from "./queries";
import { ReviewAnswer } from "./decision";
import { CommandProvider } from "./commands";
import { renderWithRouter } from "@slop-factory/router/testing";
import { screen } from "@testing-library/react";
import MarkdownView from "@slop-factory/ui/markdown_view";
import { chatLink } from "./chat_link";
import { ChatMemory } from "./chat_draft";
import { currentDecision, discussionContext } from "./decision_context";
import { busy } from "./test/fixtures";

it("binds worker evidence to the exact ordinary question and ticket, even above the JS integer limit", () => {
  const q = { ...busy.questions[0], id: 9007199254740993n };
  const data = { ...busy, questions: [q] };
  const ask = String(q.id);
  const decision = currentDecision(data, ask, "7")!;
  expect(discussionContext(decision)).toContain("question #9007199254740993 on ticket #7");
  expect(discussionContext(decision)).toContain(q.question);
  expect(currentDecision(data, String(Number(q.id)), "7")).toBeUndefined();
  expect(currentDecision(data, ask, "8")).toBeUndefined();
  expect(currentDecision({ ...data, agents: [] }, ask, "7")).toBeUndefined();
  expect(currentDecision({ ...data, queue: [] }, ask, "7")).toBeUndefined();
  expect(currentDecision({ ...data, questions: [{ ...q, permission: true }] }, ask, "7")).toBeUndefined();
});

it("keeps discussion drafts separate from the normal chat and other questions", () => {
  const memory = new ChatMemory();
  memory.forChat(7n).edit("ordinary");
  memory.forChat(7n, "5").edit("first question");
  expect(memory.forChat(7n, "6").snapshot().text).toBe("");
  expect(memory.forChat(7n).snapshot().text).toBe("ordinary");
  expect(memory.forChat(7n, "5").snapshot().text).toBe("first question");
});

const href = (name: string) => screen.getByRole("link", { name }).getAttribute("href");

it("constructs local routes from recognized references and ignores model labels and injected destinations", async () => {
  const text = [
    "[Approve](review:7)", "[foo](question:5)", "[bar](ticket:2)", "[progress](status:7)",
    "[bad](ticket:1?menu=open)", "[bad](status:01)", "[bad](review:0)", "[bad](ticket:9223372036854775808)",
    "[bad](javascript:alert)", "[bad](//example.invalid)", "[bad](/?view=attention)", "[bad](answer:5)",
  ].join(" ");
  await renderWithRouter(<MarkdownView renderLink={chatLink} text={text} />, { initialPath: "/?view=chat&chat=9&ask=5&subject=7" });
  expect(screen.getAllByRole("link")).toHaveLength(4);
  expect(href("#7 Reviews")).toContain("part=review");
  expect(href("#7 Progress")).toContain("part=status");
  expect(href("#2 Ticket")).toContain("ticket=2");
  expect(href("#2 Ticket")).toContain("ask=5");
  expect(href("Question #5")).toBe("/?view=attention&item=ask-5");
});

it("withholds cached answer controls until a fresh check and never redirects to a replacement ask", async () => {
  const cache = createCache();
  cache.setQueryData(dashboard.queryKey, busy);
  let finish!: (value: typeof busy) => void;
  const refresh = new Promise<typeof busy>(resolve => { finish = resolve; });
  const read = vi.spyOn(client, "getDashboard").mockReturnValue(refresh);
  onTestFinished(() => { read.mockRestore(); });
  await renderWithRouter(
    <QueryClientProvider client={cache}>
      <Connected value><CommandProvider><ReviewAnswer ask="5" subject="7" /></CommandProvider></Connected>
    </QueryClientProvider>,
  );
  expect(read).toHaveBeenCalledOnce();
  expect(screen.queryByLabelText("Send answer")).toBeNull();
  finish({ ...busy, questions: [{ ...busy.questions[0], id: 6n }] });
  await screen.findByText(/Question #5 is no longer available/);
  expect(screen.queryByLabelText("Send answer")).toBeNull();
});
