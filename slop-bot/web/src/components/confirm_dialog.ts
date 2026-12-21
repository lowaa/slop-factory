import { h } from "../dom";
import { openModal } from "./modal";

export interface ConfirmOptions {
  title: string;
  message: string;
  confirmLabel?: string;
  cancelLabel?: string;
}

// Resolves true when the user confirms, false when they cancel or dismiss.
export function confirmDialog(options: ConfirmOptions): Promise<boolean> {
  return new Promise((resolve) => {
    let answered = false;
    const answer = (value: boolean) => {
      if (answered) return;
      answered = true;
      modal.close();
      resolve(value);
    };
    const acceptBtn = h(
      "button",
      {
        type: "button",
        class: "btn btn--danger",
        "data-testid": "confirm-accept",
        onclick: () => answer(true),
      },
      options.confirmLabel ?? "Delete",
    );
    const cancelBtn = h(
      "button",
      {
        type: "button",
        class: "btn",
        "data-testid": "confirm-cancel",
        onclick: () => answer(false),
      },
      options.cancelLabel ?? "Cancel",
    );
    const content = h(
      "p",
      { class: "confirm__message", "data-testid": "confirm-message", text: options.message },
    );
    const footer = h("div", { class: "dialog__footer" }, cancelBtn, acceptBtn);
    const modal = openModal({
      testId: "confirm-dialog",
      title: options.title,
      content,
      footer,
      small: true,
      onClose: () => {
        if (!answered) {
          answered = true;
          resolve(false);
        }
      },
    });
    // Put keyboard focus on Cancel: the safe default for a destructive action.
    cancelBtn.focus();
  });
}