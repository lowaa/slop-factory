import { useEffect, useRef, useState, type ReactNode } from "react";
import Button from "@slop-factory/ui/button";
import { Pencil } from "lucide-react";
import { TitleForm } from "../title_form";
import type { ChatName } from "./outbox";
import type { DeskState, VoiceDesk } from "./voice_desk";

// Renamable shows a chat by what it is given, beside a button to rename it.
export function Renamable({ desk, chat, label, renamed, children }: {
  desk: VoiceDesk; chat: ChatName; label: string; renamed?: () => void; children: ReactNode;
}) {
  const [editing, setEditing] = useState(false);
  const [saving, setSaving] = useState(false);
  const [problem, setProblem] = useState<string>();
  const pencil = useRef<HTMLSpanElement>(null);
  const edited = useRef(false);
  useEffect(() => {
    if (!editing && edited.current) pencil.current?.querySelector("button")?.focus();
    edited.current = editing;
  }, [editing]);
  const close = () => { setProblem(undefined); setEditing(false); };
  async function save(title: string) {
    if (title === chat.title) {
      close();
      return;
    }
    setSaving(true);
    setProblem(undefined);
    const wrong = await desk.switchboard.rename(chat, title);
    setSaving(false);
    setProblem(wrong);
    if (wrong) return;
    setEditing(false);
    renamed?.();
  }
  if (!editing) {
    return (
      <div className="voice-renamable">
        {children}
        <span ref={pencil}><Button variant="ghost" aria-label={label} title={label} onClick={() => setEditing(true)}><Pencil aria-hidden size={18} /></Button></span>
      </div>
    );
  }
  return (
    <div className="voice-renaming">
      <TitleForm title={chat.title} save={title => void save(title)} cancel={() => { if (!saving) close(); }}>
        <Button variant="primary" type="submit" disabled={saving}>{saving ? "Saving…" : "Save"}</Button>
        <Button disabled={saving} onClick={close}>Cancel</Button>
      </TitleForm>
      {problem && <p role="alert">{problem}</p>}
    </div>
  );
}

// What the page last said of itself. A new name can be undone while it shows.
export function Announcement({ desk, state: { announcement, renamed }, undone }: { desk: VoiceDesk; state: DeskState; undone?: () => void }) {
  return (
    <div className="voice-announcement">
      <output>{announcement}</output>
      {announcement && renamed?.told === announcement && (
        <Button aria-label="Undo the new name" onClick={() => { void desk.switchboard.unname().then(undone); }}>Undo</Button>
      )}
    </div>
  );
}
