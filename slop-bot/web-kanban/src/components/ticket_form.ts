import { h } from "../dom";
import { githubIssueLink } from "../links";
import { ApiError, type NewTicket, type Ticket, type TicketChange } from "../api";
import { DependentsField } from "./dependents_field";
import { openModal, type ModalHandle } from "./modal";
import "./ticket_form.scss";

const STATUSES = ["preparing", "open", "in_progress", "discussion", "done", "cancelled"];

interface TicketEdit {
  fields: TicketChange;
  // Whether it is to be the user's, when that changes.
  assign?: boolean;
}

export type TicketFormOptions =
  | { mode: "create"; onSubmit: (input: NewTicket) => Promise<void> }
  | { mode: "edit"; ticket: Ticket; onSubmit: (edit: TicketEdit) => Promise<void>; onDelete: () => void };

function parseRepos(value: string): string[] {
  const seen = new Set<string>();
  for (const part of value.split(",")) {
    const repo = part.trim();
    if (repo) seen.add(repo);
  }
  return [...seen];
}

function field(label: string, control: HTMLElement, hint?: HTMLElement | null): HTMLElement {
  return h(
    "div",
    { class: "field" },
    h("label", { class: "field__label", for: control.id, text: label }),
    control,
    hint ?? null,
  );
}

export function openTicketForm(options: TicketFormOptions): ModalHandle {
  const editingTicket = options.mode === "edit" ? options.ticket : undefined;
  const editing = editingTicket !== undefined;
  const formId = `ticket-form-${Date.now()}-${Math.floor(Math.random() * 1e6)}`;
  const locked = editingTicket?.githubIssue !== undefined;
  const issue = editingTicket ? githubIssueLink(editingTicket) : null;
  const issueNumber = editingTicket?.githubIssue?.number;

  const titleInput = h("input", {
    type: "text",
    class: "input",
    id: `${formId}-title`,
    "data-testid": "form-title",
    value: editingTicket?.title ?? "",
    required: true,
    placeholder: "Short summary",
    disabled: locked,
    autocomplete: "off",
  });
  const bodyInput = h(
    "textarea",
    {
      class: "textarea",
      id: `${formId}-body`,
      "data-testid": "form-body",
      rows: "5",
      placeholder: "What needs doing?",
      disabled: locked,
    },
    editingTicket?.body ?? "",
  );
  const reposInput = h("input", {
    type: "text",
    class: "input",
    id: `${formId}-repos`,
    "data-testid": "form-repos",
    value: (editingTicket?.repos ?? []).join(", "),
    placeholder: "owner/repo, owner/other",
    autocomplete: "off",
  });

  const fields: HTMLElement[] = [];

  const lockHint: HTMLElement | null =
    locked && editingTicket
      ? h(
          "span",
          { class: "field__hint field__hint--warn", "data-testid": "github-lock-hint" },
          issue
            ? h(
                "a",
                { href: issue.href, target: "_blank", rel: "noopener noreferrer", class: "ticket-form__issue-link" },
                `Locked by GitHub issue #${issueNumber ?? "?"}`,
              )
            : `Locked by GitHub issue #${issueNumber ?? "?"}`,
        )
      : null;

  fields.push(field("Title", titleInput, lockHint));
  fields.push(field("Description", bodyInput));
  fields.push(field("Repos (comma separated)", reposInput));

  // Create-only controls.
  let kindSelect: HTMLSelectElement | null = null;
  let parentInput: HTMLInputElement | null = null;
  let assignInput: HTMLInputElement | null = null;
  if (!editingTicket) {
    kindSelect = h(
      "select",
      { class: "select", id: `${formId}-kind`, "data-testid": "form-kind" },
      h("option", { value: "task", text: "Task" }),
      h("option", { value: "epic", text: "Epic" }),
    );
    parentInput = h("input", {
      type: "text",
      class: "input",
      id: `${formId}-parent`,
      "data-testid": "form-parent",
      placeholder: "Epic or parent ticket id (optional)",
      autocomplete: "off",
    });
    assignInput = h("input", {
      type: "checkbox",
      id: `${formId}-assign`,
      "data-testid": "form-assign",
    });
    fields.push(field("Kind", kindSelect));
    fields.push(field("Parent ticket (optional)", parentInput));
    fields.push(
      h(
        "div",
        { class: "field" },
        h("label", { class: "checkbox", for: `${formId}-assign` }, assignInput, "Assign to me"),
      ),
    );
  }

  // Edit-only controls.
  let statusSelect: HTMLSelectElement | null = null;
  let editAssignInput: HTMLInputElement | null = null;
  let autoMergeInput: HTMLInputElement | null = null;
  let urgentInput: HTMLInputElement | null = null;
  let urgentReasonInput: HTMLInputElement | null = null;
  let urgentReasonField: HTMLElement | null = null;
  let withChildrenInput: HTMLInputElement | null = null;
  let withChildrenField: HTMLElement | null = null;
  const dependents = new DependentsField(formId);
  if (editingTicket) {
    const current = editingTicket;
    const statuses = STATUSES.includes(current.status) ? STATUSES : [...STATUSES, current.status];
    statusSelect = h(
      "select",
      { class: "select", id: `${formId}-status`, "data-testid": "form-status" },
      ...statuses.map((status) =>
        h("option", {
          value: status,
          text: status.replace(/_/g, " "),
          selected: status === current.status,
        }),
      ),
    );

    editAssignInput = h("input", {
      type: "checkbox",
      id: `${formId}-assign`,
      "data-testid": "form-assign",
      checked: Boolean(current.assignee),
    });
    autoMergeInput = h("input", {
      type: "checkbox",
      id: `${formId}-auto-merge`,
      "data-testid": "form-auto-merge",
      checked: current.autoMerge,
    });
    urgentInput = h("input", {
      type: "checkbox",
      id: `${formId}-urgent`,
      "data-testid": "form-urgent",
      checked: current.urgent,
    });
    urgentReasonInput = h("input", {
      type: "text",
      class: "input",
      id: `${formId}-urgent-reason`,
      "data-testid": "form-urgent-reason",
      value: current.urgentReason,
      placeholder: "Why is this urgent?",
      autocomplete: "off",
    });
    urgentReasonField = field("Urgent reason", urgentReasonInput);
    const urgentCheckbox = urgentInput;
    const reasonField = urgentReasonField;
    const syncUrgentReason = () => {
      reasonField.hidden = !urgentCheckbox.checked;
    };
    urgentCheckbox.addEventListener("change", syncUrgentReason);
    syncUrgentReason();

    const openChildren = current.workflow?.openChildren ?? [];
    withChildrenInput = h("input", {
      type: "checkbox",
      id: `${formId}-with-children`,
      "data-testid": "form-with-children",
    });
    withChildrenField = field(
      "Cancel these children too",
      h(
        "label",
        { class: "checkbox", for: `${formId}-with-children` },
        withChildrenInput,
        `Also cancel these open child tickets: ${openChildren.map((id) => `#${id}`).join(", ")}`,
      ),
    );
    withChildrenField.hidden = true;
    const syncWithChildren = () => {
      withChildrenField!.hidden = !(statusSelect!.value === "cancelled" && openChildren.length > 0);
    };
    statusSelect.addEventListener("change", syncWithChildren);
    // Either changes what would be cancelled, so what waits on it is asked anew.
    for (const input of [statusSelect, withChildrenInput]) input.addEventListener("change", () => dependents.reset());
    syncWithChildren();

    fields.push(field("Status", statusSelect));
    fields.push(withChildrenField);
    fields.push(dependents.el);
    fields.push(
      h(
        "div",
        { class: "field ticket-form__checks" },
        h("label", { class: "checkbox", for: `${formId}-assign` }, editAssignInput, "Assign to me"),
        h("label", { class: "checkbox", for: `${formId}-auto-merge` }, autoMergeInput, "Auto-merge"),
        h("label", { class: "checkbox", for: `${formId}-urgent` }, urgentInput, "Urgent"),
      ),
    );
    fields.push(urgentReasonField);

    const wf = current.workflow;
    if (wf && (wf.stage || wf.role || wf.kind)) {
      const summary = [wf.kind, wf.role, wf.stage].filter(Boolean).join(" · ");
      fields.push(h("p", { class: "ticket-form__workflow", text: `Workflow: ${summary}` }));
    }
  }

  const errorEl = h("p", { class: "ticket-form__error", "data-testid": "form-error", role: "alert", hidden: true });

  const form = h(
    "form",
    {
      id: formId,
      class: "ticket-form",
      "data-testid": "ticket-form",
      novalidate: true,
      onsubmit: (event: Event) => {
        event.preventDefault();
        void submit();
      },
    },
    ...fields,
    errorEl,
  );

  let busy = false;
  const submitBtn = h(
    "button",
    { type: "submit", form: formId, class: "btn btn--primary", "data-testid": "form-submit" },
    editing ? "Save changes" : "Create ticket",
  );
  const cancelBtn = h(
    "button",
    {
      type: "button",
      class: "btn",
      "data-testid": "form-cancel",
      onclick: () => modal.close(),
    },
    "Cancel",
  );
  const deleteBtn = editingTicket
    ? h(
        "button",
        {
          type: "button",
          class: "btn btn--danger",
          "data-testid": "form-delete",
          onclick: () => options.mode === "edit" && options.onDelete(),
        },
        "Delete",
      )
    : null;

  const footer = h("div", { class: "dialog__footer" }, deleteBtn, cancelBtn, submitBtn);

  const showError = (message: string) => {
    errorEl.textContent = message;
    errorEl.hidden = false;
  };

  const requiredTitle = (): string => {
    const title = titleInput.value.trim();
    if (!title) throw new Error("Title is required");
    return title;
  };

  const buildCreate = (): NewTicket => ({
    title: requiredTitle(),
    body: bodyInput.value,
    kind: kindSelect?.value === "epic" ? "epic" : "task",
    repos: parseRepos(reposInput.value),
    assign: assignInput?.checked,
    parent: parentInput?.value.trim(),
  });

  const buildEdit = (ticket: Ticket): TicketEdit => {
    const changed: TicketChange = {};
    if (!locked) {
      const title = requiredTitle();
      if (title !== ticket.title) changed.title = title;
      if (bodyInput.value !== ticket.body) changed.body = bodyInput.value;
    }
    const repos = parseRepos(reposInput.value);
    if (repos.join() !== ticket.repos.join()) changed.repos = { repos };
    if (statusSelect && statusSelect.value !== ticket.status) changed.status = statusSelect.value;
    if (changed.status === "cancelled" && withChildrenInput?.checked) changed.withChildren = true;
    if (changed.status === "cancelled") changed.dependents = dependents.decision();
    const autoMerge = Boolean(autoMergeInput?.checked);
    if (autoMerge !== ticket.autoMerge) changed.autoMerge = autoMerge;
    const urgent = Boolean(urgentInput?.checked);
    if (urgent !== ticket.urgent) changed.urgent = urgent;
    const reason = urgentReasonInput?.value.trim() ?? "";
    if (urgent && reason !== ticket.urgentReason) {
      // The daemon takes a reason only with the flag it explains.
      changed.urgent = true;
      changed.urgentReason = reason;
    }
    const assign = Boolean(editAssignInput?.checked);
    return assign === Boolean(ticket.assignee) ? { fields: changed } : { fields: changed, assign };
  };

  // What submitting does, or null when nothing was changed.
  const prepare = (): (() => Promise<void>) | null => {
    if (options.mode === "create") {
      const input = buildCreate();
      return () => options.onSubmit(input);
    }
    const edit = buildEdit(options.ticket);
    if (Object.keys(edit.fields).length === 0 && edit.assign === undefined) return null;
    return () => options.onSubmit(edit);
  };

  async function submit(): Promise<void> {
    if (busy) return;
    errorEl.hidden = true;
    let save: (() => Promise<void>) | null;
    try {
      save = prepare();
    } catch (error) {
      showError(error instanceof Error ? error.message : "Invalid input");
      return;
    }
    if (!save) {
      modal.close();
      return;
    }
    busy = true;
    submitBtn.disabled = true;
    submitBtn.textContent = editingTicket ? "Saving…" : "Creating…";
    try {
      await save();
      modal.close();
    } catch (error) {
      if (error instanceof ApiError && error.dependents) dependents.ask(error.dependents);
      else showError(error instanceof Error ? error.message : "Something went wrong");
    } finally {
      busy = false;
      submitBtn.disabled = false;
      submitBtn.textContent = editingTicket ? "Save changes" : "Create ticket";
    }
  }

  const modal = openModal({
    testId: editingTicket ? "edit-ticket-dialog" : "create-ticket-dialog",
    title: editingTicket ? `Edit ticket #${editingTicket.id}` : "New ticket",
    content: form,
    footer,
  });

  // Focus the first field the user can type into (title is disabled when locked).
  if (locked) reposInput.focus();
  else titleInput.focus();

  return modal;
}
