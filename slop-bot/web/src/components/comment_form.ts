import { insertAtCursor, wireImageInput } from "../attachments";
import { h } from "../dom";

function errorText(error: unknown, fallback: string): string {
  return error instanceof Error ? error.message : fallback;
}

// One ticket's comment box. Each ticket keeps its own while it holds
// anything, so a draft, an image still uploading or a failed send stays with
// the ticket it is for, whatever the drawer shows meanwhile.
export class CommentForm {
  readonly el: HTMLElement;
  private readonly input: HTMLTextAreaElement;
  private readonly submit: HTMLButtonElement;
  private readonly error: HTMLElement;
  private readonly onSubmit: (body: string) => Promise<void>;
  private uploads = 0;
  private sending = false;

  constructor(ticketId: string, onSubmit: (body: string) => Promise<void>) {
    this.onSubmit = onSubmit;
    this.input = h("textarea", {
      class: "textarea",
      id: "comment-input",
      "data-testid": "comment-input",
      rows: "3",
      placeholder: "Add a comment…",
      "aria-label": "Add a comment",
      oninput: () => this.sync(),
      onkeydown: (event: KeyboardEvent) => {
        if (event.key === "Enter" && (event.metaKey || event.ctrlKey)) {
          event.preventDefault();
          void this.send();
        }
      },
    });
    this.error = h("p", { class: "drawer__error", "data-testid": "comment-error", role: "alert", hidden: true });
    this.submit = h("button", { type: "submit", class: "btn btn--primary", "data-testid": "comment-submit" });
    this.el = h(
      "form",
      {
        class: "comment-form",
        "data-testid": "comment-form",
        onsubmit: (event: Event) => {
          event.preventDefault();
          void this.send();
        },
      },
      h("label", { class: "sr-only", for: "comment-input", text: "Add a comment" }),
      this.input,
      this.error,
      h("div", { class: "comment-form__actions" }, this.submit),
    );
    wireImageInput(this.input, {
      ticket: () => ticketId,
      insert: (markdown) => insertAtCursor(this.input, markdown, "\n"),
      onError: (message) => this.setError(message),
      onUploading: (change) => {
        this.uploads += change;
        this.sync();
      },
    });
    this.sync();
  }

  text(): string {
    return this.input.value.trim();
  }

  // Whether the form can be dropped without losing anything.
  isEmpty(): boolean {
    return this.text() === "" && this.uploads === 0 && !this.sending && this.error.hidden === true;
  }

  // Empties the box once its text is sent, unless it has changed since.
  clearSent(sent: string): void {
    if (this.text() === sent) this.input.value = "";
    this.sync();
  }

  setError(message: string | null): void {
    this.error.textContent = message ?? "";
    this.error.hidden = message === null;
  }

  private sync(): void {
    this.submit.disabled = this.sending || this.uploads > 0 || !this.text();
    this.submit.textContent = this.sending ? "Adding…" : this.uploads > 0 ? "Uploading image…" : "Add comment";
    this.input.disabled = this.sending;
  }

  private async send(): Promise<void> {
    const body = this.text();
    if (!body || this.sending || this.uploads > 0) return;
    this.sending = true;
    this.setError(null);
    this.sync();
    try {
      await this.onSubmit(body);
      this.clearSent(body);
    } catch (error) {
      this.setError(errorText(error, "Couldn't add comment"));
    } finally {
      this.sending = false;
      this.sync();
    }
  }
}
