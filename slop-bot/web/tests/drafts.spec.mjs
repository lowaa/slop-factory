import { test, expect } from "../../../dev-tools/browser/fixture.mjs";
import { mockApi, ticket } from "./helpers.mjs";

const STAMP = "2026-01-01T00:00:00.000Z";
const card = (page, id) => page.locator(`[data-testid="ticket-card"][data-ticket-id="${id}"]`);

async function openTicket(page, id) {
  await card(page, id).click();
  await expect(page.getByTestId("drawer-id")).toHaveText(`#${id}`);
}

async function closeDrawer(page) {
  await page.getByTestId("drawer-close").click();
  await expect(page.getByTestId("ticket-drawer")).toBeHidden();
}

const pasteImage = (input, name = "shot.png") =>
  input.evaluate((el, file) => {
    const data = new DataTransfer();
    data.items.add(new File([new Uint8Array([1, 2, 3])], file, { type: "image/png" }));
    el.dispatchEvent(new ClipboardEvent("paste", { clipboardData: data, bubbles: true, cancelable: true }));
  }, name);

const two = () => [ticket({ id: "1", title: "First" }), ticket({ id: "2", title: "Second" })];

test.describe("comment drafts", () => {
  test("stay with their ticket when the drawer closes or shows another", async ({ page }) => {
    const api = mockApi(two());
    await api.install(page);
    await page.goto("/");
    const input = page.getByTestId("comment-input");

    await openTicket(page, "1");
    await input.fill("about the first");
    await closeDrawer(page);
    await openTicket(page, "2");
    await expect(input).toHaveValue("");
    await input.fill("about the second");
    await closeDrawer(page);
    await openTicket(page, "1");
    await expect(input).toHaveValue("about the first");
    await page.getByTestId("comment-submit").click();
    await expect(page.getByTestId("comment-body")).toHaveText("about the first");
    expect(api.last("POST", "/v1/tickets/1/comments").body).toEqual({ body: "about the first" });
    await expect(input).toHaveValue("");
    await closeDrawer(page);
    await openTicket(page, "2");
    await expect(input).toHaveValue("about the second");
  });

  test("a comment still being sent doesn't clear another ticket's draft", async ({ page }) => {
    const api = mockApi(two());
    await api.install(page);
    await page.goto("/");
    const input = page.getByTestId("comment-input");
    const slow = api.hold("POST", "/v1/tickets/1/comments");

    await openTicket(page, "1");
    await input.fill("slow to send");
    await page.getByTestId("comment-submit").click();
    await slow.arrived;
    await closeDrawer(page);
    await openTicket(page, "2");
    await input.fill("typed meanwhile");
    slow.release();
    await expect.poll(() => api.tickets[0].comments.length).toBe(1);
    await expect(card(page, "1").getByTestId("card-comments")).toContainText("1");
    await expect(input).toHaveValue("typed meanwhile");
    await closeDrawer(page);
    await openTicket(page, "1");
    await expect(input).toHaveValue("");
  });

  test("an image still uploading lands on the ticket it was pasted on", async ({ page }) => {
    const api = mockApi(two());
    await api.install(page);
    await page.goto("/");
    const input = page.getByTestId("comment-input");
    const slow = api.hold("POST", "/v1/attachments");

    await openTicket(page, "1");
    await input.fill("see");
    await pasteImage(input);
    await slow.arrived;
    await expect(page.getByTestId("comment-submit")).toBeDisabled();
    await expect(page.getByTestId("comment-submit")).toHaveText("Uploading image…");
    await closeDrawer(page);
    await openTicket(page, "2");
    slow.release();
    await closeDrawer(page);
    await openTicket(page, "1");
    await expect(input).toHaveValue(/^see\n!\[shot\.png\]\(\/v1\/attachments\/[a-f0-9]+\.png\)$/);
    await expect(page.getByTestId("comment-submit")).toBeEnabled();
    expect(api.last("POST", "/v1/attachments").body.ticket).toBe("1");
    await closeDrawer(page);
    await openTicket(page, "2");
    await expect(input).toHaveValue("");
  });

  test("a failed upload says so and keeps the text", async ({ page }) => {
    const api = mockApi(two());
    await api.install(page);
    await page.route("**/v1/attachments", (route) =>
      route.fulfill({ status: 413, contentType: "application/json", body: JSON.stringify({ error: "storage quota exceeded" }) }),
    );
    await page.goto("/");
    await openTicket(page, "1");
    await page.getByTestId("comment-input").fill("see");
    await pasteImage(page.getByTestId("comment-input"));
    await expect(page.getByTestId("comment-error")).toHaveText("storage quota exceeded");
    await expect(page.getByTestId("comment-input")).toHaveValue("see");
    await expect(page.getByTestId("comment-submit")).toBeEnabled();
  });
});

const PEER = "t11-ac25e425bc3dad4a";
const message = (id, body, extra = {}) => ({
  id,
  body,
  from: PEER,
  to: "user",
  kind: "tell",
  ticket: "11",
  status: "unread",
  answerable: true,
  created_at: STAMP,
  ...extra,
});

async function openConversation(page, api) {
  await page.clock.install();
  await api.install(page);
  await page.goto("/");
  await page.getByTestId("inbox-button").click();
  await page.getByTestId("inbox-conversation").click();
  await expect(page.getByTestId("inbox-item")).toHaveCount(1);
}

test.describe("inbox replies", () => {
  test("the box empties once a reply is sent, and keeps the focus", async ({ page }) => {
    const api = mockApi([], { inbox: [message(1, "hello")] });
    await openConversation(page, api);
    const input = page.getByTestId("inbox-reply-input");
    await input.fill("on it");
    await input.press("Enter");
    await expect(page.getByTestId("inbox-item")).toHaveCount(2);
    await expect(input).toHaveValue("");
    await expect(input).toBeFocused();
    expect(api.count("POST", "/v1/tell")).toBe(1);
  });

  test("a new message takes neither the focus nor the draft", async ({ page }) => {
    const api = mockApi([], { inbox: [message(1, "hello")] });
    await openConversation(page, api);
    const input = page.getByTestId("inbox-reply-input");
    await input.pressSequentially("half a rep");
    api.addMessage(message(2, "one more thing"));
    await page.clock.runFor(3500);
    await expect(page.getByTestId("inbox-item")).toHaveCount(2);
    await expect(input).toBeFocused();
    await page.keyboard.type("ly");
    await expect(input).toHaveValue("half a reply");
  });

  test("a session that ends keeps a reply being written", async ({ page }) => {
    const api = mockApi([ticket({ id: "11" })], { inbox: [message(1, "hello")], endedPeers: [PEER] });
    await openConversation(page, api);
    const input = page.getByTestId("inbox-reply-input");
    await input.fill("thanks");
    api.state.inbox[0].answerable = false;
    api.addMessage(message(2, "bye", { answerable: false }));
    await page.clock.runFor(3500);
    await expect(page.getByTestId("inbox-item")).toHaveCount(2);
    await expect(input).toHaveValue("thanks");
    await page.getByTestId("inbox-reply-send").click();
    await expect(page.getByTestId("inbox-reply-note")).toContainText("comment on ticket #11");
    expect(api.last("POST", "/v1/tickets/11/comments").body).toEqual({ body: "thanks" });
  });

  test("an image pasted into a reply is filed under the conversation's ticket", async ({ page }) => {
    const api = mockApi([], { inbox: [message(1, "hello")] });
    await openConversation(page, api);
    const input = page.getByTestId("inbox-reply-input");
    await input.fill("see");
    await pasteImage(input);
    await expect(input).toHaveValue(/^see !\[shot\.png\]/);
    expect(api.last("POST", "/v1/attachments").body.ticket).toBe("11");
  });
});

test("a changed reason on an urgent ticket is saved", async ({ page }) => {
  const api = mockApi([ticket({ id: "1", urgent: true, urgent_reason: "main is red" })]);
  await api.install(page);
  await page.goto("/");
  await openTicket(page, "1");
  await page.getByTestId("ticket-edit").click();
  await page.getByTestId("form-urgent-reason").fill("the build is broken");
  await page.getByTestId("form-submit").click();
  await expect(page.getByTestId("edit-ticket-dialog")).toHaveCount(0);
  expect(api.last("PATCH", "/v1/tickets/1").body).toEqual({ urgent: true, urgent_reason: "the build is broken" });
  await expect(page.getByTestId("drawer-urgent")).toHaveText("the build is broken");
});
