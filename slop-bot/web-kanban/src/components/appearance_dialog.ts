import { h } from "../dom";
import { THEME_LABELS, THEME_VALUES, type Theme, type ThemeController } from "../theme";
import { openModal } from "./modal";
import "./appearance_dialog.scss";

export function openAppearanceDialog(theme: ThemeController): void {
  const inputs = new Map<Theme, HTMLInputElement>();

  const options = THEME_VALUES.map((value) => {
    const input = h("input", {
      type: "radio",
      name: "appearance",
      value,
      "data-testid": `appearance-${value}`,
      checked: value === theme.current,
      onchange: () => {
        if (input.checked) theme.select(value);
      },
    });
    inputs.set(value, input);
    return h(
      "label",
      { class: "appearance__option" },
      input,
      h("span", { text: THEME_LABELS[value] }),
    );
  });

  const content = h(
    "fieldset",
    { class: "appearance" },
    h("legend", { class: "field__label appearance__legend", text: "Appearance" }),
    h("div", { class: "appearance__options" }, ...options),
    h("p", {
      class: "field__hint",
      text: "System follows your device's light or dark setting. Your choice is remembered on this device.",
    }),
  );

  const doneBtn = h(
    "button",
    {
      type: "button",
      class: "btn",
      "data-testid": "appearance-done",
      onclick: () => modal.close(),
    },
    "Done",
  );

  const unsubscribe = theme.subscribe((current) => {
    for (const [value, input] of inputs) input.checked = value === current;
  });

  const modal = openModal({
    testId: "appearance-dialog",
    title: "Appearance",
    content,
    footer: h("div", { class: "dialog__footer" }, doneBtn),
    small: true,
    onClose: () => unsubscribe(),
  });

  (inputs.get(theme.current) ?? inputs.get("system"))?.focus();
}
