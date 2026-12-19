import { h } from "../dom";
import { getToken, setToken } from "../api";
import { openModal } from "./modal";

export interface TokenDialogResult {
  saved: boolean;
  token: string | null;
}

// Ask for (or clear) the bearer token stored in localStorage.slopToken.
// Resolves {saved: true} when a non-empty token was saved, {saved: false}
// when the user cancelled. `saved` is also true for "clear" only when a
// token was actually removed, so a caller retrying a 401 can tell.
export function tokenDialog(options: { reason?: string } = {}): Promise<TokenDialogResult> {
  return new Promise((resolve) => {
    let result: TokenDialogResult = { saved: false, token: null };
    const existing = getToken();

    const input = h("input", {
      type: "password",
      class: "input",
      id: "token-input",
      "data-testid": "token-input",
      value: existing ?? "",
      placeholder: "API token",
      autocomplete: "off",
      spellcheck: "false",
    });

    const errorEl = h("p", { class: "ticket-form__error", "data-testid": "token-error", role: "alert", hidden: true });

    const save = () => {
      const value = input.value.trim();
      if (!value) {
        errorEl.textContent = "Enter a token, or cancel.";
        errorEl.hidden = false;
        return;
      }
      setToken(value);
      result = { saved: true, token: value };
      modal.close();
    };

    const clearBtn = existing
      ? h(
          "button",
          {
            type: "button",
            class: "btn btn--ghost",
            "data-testid": "token-clear",
            onclick: () => {
              setToken(null);
              result = { saved: true, token: null };
              modal.close();
            },
          },
          "Clear token",
        )
      : null;

    const form = h(
      "form",
      {
        id: "token-form",
        class: "token-form",
        "data-testid": "token-form",
        onsubmit: (event: Event) => {
          event.preventDefault();
          save();
        },
      },
      options.reason
        ? h("p", { class: "token-form__reason", "data-testid": "token-reason", text: options.reason })
        : null,
      h(
        "div",
        { class: "field" },
        h("label", { class: "field__label", for: "token-input", text: "Bearer token" }),
        input,
        h("span", {
          class: "field__hint",
          text: "Stored in this browser as localStorage.slopToken and sent as Authorization: Bearer <token>.",
        }),
      ),
      errorEl,
    );

    const cancelBtn = h(
      "button",
      {
        type: "button",
        class: "btn",
        "data-testid": "token-cancel",
        onclick: () => modal.close(),
      },
      "Cancel",
    );
    const saveBtn = h(
      "button",
      { type: "submit", form: "token-form", class: "btn btn--primary", "data-testid": "token-save" },
      "Save token",
    );
    const footer = h("div", { class: "dialog__footer" }, clearBtn, cancelBtn, saveBtn);

    const modal = openModal({
      testId: "token-dialog",
      title: "API token",
      content: form,
      footer,
      small: true,
      onClose: () => resolve(result),
    });
    input.focus();
    input.select();
  });
}