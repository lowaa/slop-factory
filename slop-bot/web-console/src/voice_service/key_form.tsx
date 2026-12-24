import { useId, useState, type FormEvent } from "react";
import Button from "@slop-factory/ui/button";
import type { VoiceAdmin } from "./admin";
import "./service_page.scss";

export function KeyForm({ admin, refused }: { admin: VoiceAdmin; refused: boolean }) {
  const [trying, setTrying] = useState(false);
  const [away, setAway] = useState(false);
  const id = useId();
  const problem = away ? "Slop Voice didn’t answer. Try again." : refused && !trying ? "Slop Voice didn’t take that key." : undefined;

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const key = event.currentTarget.querySelector("input")!.value.trim();
    if (!key || trying) return;
    setTrying(true);
    setAway(false);
    setAway(!await admin.unlock(key));
    setTrying(false);
  }

  return (
    <form onSubmit={event => void submit(event)}>
      <h2>Enter the admin key</h2>
      <p id={id + "hint"}>It is in the file that <code>admin_secret_file</code> names on Slop Voice’s machine. This page
        keeps it in memory only, and forgets it when you reload.</p>
      <label htmlFor={id}>Admin key</label>
      {/* It has no name, so that no submission of the form could put the key in an address. */}
      <input id={id} type="password" autoComplete="off" autoCapitalize="none" spellCheck={false} required
        aria-describedby={id + "hint"} aria-invalid={!!problem} />
      {problem && <p role="alert">{problem}</p>}
      <Button type="submit" variant="primary" disabled={trying}>{trying ? "Checking…" : "Open"}</Button>
    </form>
  );
}
