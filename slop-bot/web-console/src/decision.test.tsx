import { expect, it, vi, onTestFinished } from "vitest";
import { QueryClientProvider } from "@tanstack/react-query";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { SendMessageResponseSchema } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { Connected, client, createCache, dashboard } from "./queries";
import { ReviewAnswer } from "./decision";
import { WorkerMessage } from "./attention";
import { CommandFeedback, CommandProvider } from "./commands";
import { renderWithRouter } from "@slop-factory/router/testing";
import { act, fireEvent, render, screen } from "@testing-library/react";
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

const showWorkerMessage = (cache: ReturnType<typeof createCache>) => render(
  <QueryClientProvider client={cache}>
    <CommandProvider>
      <CommandFeedback />
      <WorkerMessage agent="worker-7" />
    </CommandProvider>
  </QueryClientProvider>,
);

async function sendMessage(text: string) {
  fireEvent.change(screen.getByLabelText("Send message"), { target: { value: text } });
  await act(async () => { fireEvent.click(screen.getByRole("button", { name: "Send message" })); });
}

it("sends an attention action under the shared request ID and retries a lost response with the same ID", async () => {
  const cache = createCache();
  const sent: string[] = [];
  let lost = true;
  const send = vi.spyOn(client, "sendMessage").mockImplementation(async request => {
    sent.push(request.requestId ?? "");
    if (lost) {
      lost = false;
      throw new ConnectError("Failed to fetch", Code.Unknown);
    }
    return create(SendMessageResponseSchema, {});
  });
  onTestFinished(() => { send.mockRestore(); });
  showWorkerMessage(cache);
  await sendMessage("merge");
  expect(sent[0]).toMatch(/^[0-9a-f]{32}$/);
  await screen.findByText("Outcome unknown. Retry the same request to check.");
  await act(async () => { fireEvent.click(screen.getByRole("button", { name: "Retry same request" })); });
  expect(sent).toEqual([sent[0], sent[0]]);
  await screen.findByText("Message queued for worker-7");
  expect(screen.getByLabelText<HTMLTextAreaElement>("Send message").value).toBe("");
});

it("shows a refusal's own message on the attention page, leaves the action free and mints a new request ID", async () => {
  const cache = createCache();
  const sent: string[] = [];
  const send = vi.spyOn(client, "sendMessage").mockImplementation(async request => {
    sent.push(request.requestId ?? "");
    if (sent.length === 1) throw new ConnectError("target or request changed, refresh", Code.FailedPrecondition);
    return create(SendMessageResponseSchema, {});
  });
  onTestFinished(() => { send.mockRestore(); });
  showWorkerMessage(cache);
  await sendMessage("merge");
  await screen.findByText("target or request changed, refresh");
  expect(screen.queryByRole("button", { name: "Retry same request" })).toBeNull();
  expect(screen.getByRole<HTMLButtonElement>("button", { name: "Send message" }).disabled).toBe(false);
  await sendMessage("merge");
  expect(sent).toHaveLength(2);
  expect(sent[0]).toMatch(/^[0-9a-f]{32}$/);
  expect(sent[1]).not.toBe(sent[0]);
  await screen.findByText("Message queued for worker-7");
});

it("blocks an attention action after an unconfirmed submission until dismissed, then uses a new request ID", async () => {
  const cache = createCache();
  const sent: string[] = [];
  const send = vi.spyOn(client, "sendMessage").mockImplementation(async request => {
    sent.push(request.requestId ?? "");
    if (sent.length === 1) throw new ConnectError("Submission unconfirmed. Check the queue before submitting again.", Code.AlreadyExists);
    return create(SendMessageResponseSchema, {});
  });
  onTestFinished(() => { send.mockRestore(); });
  showWorkerMessage(cache);
  await sendMessage("merge");
  await screen.findByText("Submission unconfirmed. Check the queue before submitting again.");
  expect(screen.getByRole<HTMLButtonElement>("button", { name: "Send message" }).disabled).toBe(true);
  expect(screen.queryByRole("button", { name: "Retry same request" })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "Dismiss" }));
  await sendMessage("merge");
  expect(sent).toHaveLength(2);
  expect(sent[0]).toMatch(/^[0-9a-f]{32}$/);
  expect(sent[1]).not.toBe(sent[0]);
  await screen.findByText("Message queued for worker-7");
});
