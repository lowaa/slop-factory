import { useEffect, useRef } from "react";
import Button from "@slop-factory/ui/button";
import type { Desk } from "./desk";
import { howToAnswer } from "./questions";
import { isOfList, type Ask, type CommandQuestion } from "./command_question";
import { Doubts, TicketsNamed } from "./voice_question";
import { describe, scopeName, targetName } from "./wording";

function heading(ask: Ask) {
  switch (ask.kind) {
    case "confirm": return "Is this right?";
    case "which": return ask.choices.length === 1 ? "Switch to this one?" : "Which conversation?";
    case "near": return `No conversation is called “${ask.name}”`;
    case "none": return "Start a new conversation?";
    case "held": return "Send this?";
    case "clear": return ask.count > 1 ? `Clear all ${ask.count}?` : "Clear this?";
    default: return "Couldn’t confirm that was made";
  }
}

function explanation({ ask, text }: CommandQuestion) {
  switch (ask.kind) {
    case "confirm": return describe(ask.command) + ".";
    case "which":
      if (!ask.name) return ask.more ? `These were used last. The list has the rest${ask.within ? ", and you can name any of them" : ""}.` : undefined;
      return ask.more ? `These were used last of those that match “${ask.name}”. The list has the rest.` : `These match “${ask.name}”.`;
    case "near": return ask.choices.length ? "Did you mean one of these?" : undefined;
    case "held": return `“${text}”`;
    case "clear": return ask.count > 1 ? "None of them was sent." : `“${text}”`;
    case "none": return `There is none for ${targetName(ask.target)} yet.`;
    default: return `“${ask.wanted.title}” may have been made. Trying again is safe: it can’t be made twice.`;
  }
}

const accepting: Partial<Record<Ask["kind"], string>> = { confirm: "Go ahead", none: "Start", unconfirmed: "Try again", held: "Send", clear: "Clear" };

const leaving: Partial<Record<Ask["kind"], string>> = { unconfirmed: "Leave it", held: "Don’t send", clear: "Keep" };

function named(ask: Ask) {
  const target = ask.kind === "confirm" && (ask.command.do === "switch" ? ask.command.to : ask.command.do === "create" && ask.command.for);
  return target && target.kind === "ticket" ? target.id : ask.kind === "none" && ask.target.kind === "ticket" ? ask.target.id : undefined;
}

// What the page asks about a command to itself. Give it the question's key,
// so that each has the focus.
export function CommandCard({ question, desk, handsFree = false }: {
  question: CommandQuestion; desk: Desk; handsFree?: boolean;
}) {
  const { key, ask, text, aloud } = question;
  const title = useRef<HTMLHeadingElement>(null);
  useEffect(() => { title.current?.focus(); }, []);
  const more = explanation(question);
  const ticket = named(ask);
  const accept = accepting[ask.kind];
  return (
    <section className="voice-question" aria-labelledby="voice-command">
      <h2 id="voice-command" ref={title} tabIndex={-1}>{heading(ask)}</h2>
      {more && <p>{more}</p>}
      {ask.kind === "confirm" && <Doubts doubts={ask.doubts} />}
      {ticket && <TicketsNamed text={"ticket " + ticket} />}
      {(ask.kind === "which" || ask.kind === "near") && (
        <div className="voice-choices">
          {ask.choices.map(({ id, title: name, scope }) => (
            <Button key={id} onClick={() => desk.pickChat(key, id)}>{name} · {scopeName(scope)}</Button>
          ))}
        </div>
      )}
      {aloud && <p className="voice-hint">{howToAnswer(question, handsFree)}</p>}
      <div className="voice-actions">
        <Button onClick={() => desk.dropCommand(key)}>{leaving[ask.kind] ?? "Cancel"}</Button>
        {text && !leaving[ask.kind] && !isOfList(question) && <Button onClick={() => desk.sendCommandAsMessage(key)}>Send as a message</Button>}
        {accept && <Button variant="primary" onClick={() => desk.acceptCommand(key)}>{accept}</Button>}
      </div>
    </section>
  );
}
