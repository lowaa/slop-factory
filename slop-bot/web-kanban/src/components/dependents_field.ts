import type { CancelDependents, TicketChange } from "../api";
import { clear, h } from "../dom";

const CHOICES: Record<string, string> = {
  keep_blocked: "Leave them waiting on the cancelled ticket",
  unblock: "Lift this blocker from them, and no other they have",
  replace: "Have them wait on another ticket instead",
};

// DependentsField asks what the unfinished tickets that wait on a ticket being
// cancelled do. The daemon says when to ask, of which tickets, and what may be
// chosen: it knows of children cancelled with an epic, and of tickets filed
// since the page last looked.
export class DependentsField {
  readonly el: HTMLFieldSetElement;
  private readonly name: string;
  private readonly replaceWith: HTMLInputElement;
  private asked: CancelDependents | null = null;

  constructor(formId: string) {
    this.name = `${formId}-dependents`;
    this.el = h("fieldset", { class: "field ticket-form__dependents", "data-testid": "form-dependents", hidden: true });
    this.replaceWith = h("input", {
      type: "text",
      class: "input",
      "data-testid": "form-replace-with",
      "aria-label": "Ticket to wait on instead",
      placeholder: "Ticket id",
      autocomplete: "off",
      hidden: true,
    });
  }

  ask(asked: CancelDependents): void {
    this.asked = asked;
    const waits = asked.dependents.map(({ ticket, waitsOn }) => {
      const on = waitsOn === asked.ticket ? "" : ` (on #${waitsOn})`;
      return h("li", { text: `#${ticket?.id ?? "?"} ${ticket?.title ?? ""}${on}` });
    });
    const choices = asked.choices.filter((choice) => choice in CHOICES).map((choice) => {
      const input = h("input", { type: "radio", name: this.name, value: choice, "data-testid": `form-dependents-${choice}` });
      input.addEventListener("change", () => {
        this.replaceWith.hidden = choice !== "replace";
      });
      return h("label", { class: "checkbox" }, input, CHOICES[choice]);
    });
    this.replaceWith.hidden = true;
    clear(this.el);
    this.el.append(
      h("legend", { class: "field__label", text: "These wait on what you are cancelling. What do they do?" }),
      h("ul", {}, ...waits),
      ...choices,
      this.replaceWith,
    );
    this.el.hidden = false;
    this.el.querySelector("input")?.focus();
  }

  // Taken back: what was asked is no longer what is being done.
  reset(): void {
    this.asked = null;
    this.el.hidden = true;
  }

  // The choice made, or undefined when none was asked for. Throws when one was
  // and it isn't complete.
  decision(): TicketChange["dependents"] {
    if (!this.asked) return undefined;
    const choice = this.el.querySelector<HTMLInputElement>("input[type=radio]:checked")?.value;
    if (!choice) throw new Error("Choose what the waiting tickets do");
    const replaceWith = choice === "replace" ? this.replaceWith.value.trim().replace(/^#/, "") : "";
    if (choice === "replace" && !replaceWith) throw new Error("Give the ticket to wait on instead");
    return { choice, replaceWith, expect: this.asked.dependents.flatMap(({ ticket }) => ticket?.id ?? []) };
  }
}
