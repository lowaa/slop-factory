import { h, type Child } from "../dom";
import "./modal.scss";

export interface ModalHandle {
  dialog: HTMLDialogElement;
  content: HTMLElement;
  close(): void;
}

// A native modal <dialog> in the top layer: focus trapping and Escape come
// from the browser. `onClose` runs once, however the dialog was closed.
export function openModal(options: {
  testId: string;
  title: string;
  content: HTMLElement;
  footer?: Child[];
  small?: boolean;
  onClose?: () => void;
}): ModalHandle {
  const overlay = document.getElementById("overlay-root") ?? document.body;

  const dialog = h(
    "dialog",
    {
      class: `dialog${options.small ? " dialog--small" : ""}`,
      "data-testid": options.testId,
      "aria-label": options.title,
    },
    h(
      "div",
      { class: "dialog__header" },
      h("h2", { class: "dialog__title", text: options.title }),
      h(
        "button",
        {
          type: "button",
          class: "dialog__close",
          "aria-label": "Close dialog",
          "data-testid": "modal-close",
          onclick: () => dialog.close(),
        },
        "×",
      ),
    ),
    h("div", { class: "dialog__content" }, options.content),
    options.footer?.length ? h("div", { class: "dialog__footer" }, ...options.footer) : null,
  );

  let closed = false;
  const finish = () => {
    if (closed) return;
    closed = true;
    dialog.remove();
    options.onClose?.();
  };
  dialog.addEventListener("close", finish);
  dialog.addEventListener("cancel", (event) => {
    // Escape: let the close event fire, then finish() removes it.
    event.stopPropagation();
  });

  overlay.append(dialog);
  dialog.showModal();

  return {
    dialog,
    content: options.content,
    close: () => {
      if (dialog.open) dialog.close();
      else finish();
    },
  };
}