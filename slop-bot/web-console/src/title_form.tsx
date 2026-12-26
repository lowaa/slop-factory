import { useEffect, useRef, type ReactNode } from "react";
import { formText } from "./chat_api";
import "./title_form.scss";

// A conversation's title to change. The buttons are the children, one of which
// submits. cancel: it was opened for this, so it takes the focus, and Escape
// leaves it.
export function TitleForm({ title, save, cancel, children }: {
  title: string; save: (title: string) => void; cancel?: () => void; children: ReactNode;
}) {
  const field = useRef<HTMLInputElement>(null);
  const editing = !!cancel;
  useEffect(() => { if (editing) field.current?.select(); }, [editing]);
  return (
    <form className="title-form" onSubmit={event => {
      event.preventDefault();
      save(formText(new FormData(event.currentTarget), "title"));
    }}>
      <input ref={field} aria-label="Conversation title" defaultValue={title} name="title" required pattern=".*\S.*" title="A name that isn’t blank" maxLength={512}
        onKeyDown={event => {
          if (event.key !== "Escape" || !cancel) return;
          // Escape closes the panel beside it too, unless it is taken here.
          event.preventDefault();
          cancel();
        }} />
      {children}
    </form>
  );
}
