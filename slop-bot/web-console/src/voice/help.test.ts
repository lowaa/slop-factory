import { describe, expect, it } from "vitest";
import { isButton } from "./buttons";
import { asksForHelp } from "./help";
import { parseAnswer } from "./phrases";
import { agreesToCancel, mayCancel } from "./spoken_order";

const calls = [
  "What are we stuck on?", "What’s the question?", "What is the question?", "What was that?", "Say that again.", "Say it again, please.", "Repeat that.", "Repeat the question.",
  "Help.", "Help me.", "Help me out here.", "I need help.", "Can you help me?", "What can I say?", "What do I say?", "What should I say now?", "Where are we?", "Where were we?",
  "I can’t see the screen.", "I cannot see the screen.", "I can't see my phone.", "What?", "Sorry, what?", "Pardon?", "Huh?", "Again.", "One more time.", "Why?",
  "What are you waiting for?", "What are you asking?", "What are you asking me?", "Why are you asking me that?", "What are we waiting for?", "What's going on?", "What’s happening?",
  "What did you say?", "What did I say?", "What did you hear?", "What do you want?", "What do you want me to say?", "What do you need from me?", "What do I do?", "What do I do now?",
  "What are my options?", "What are the options?", "What are the choices?", "How do I answer?", "How do I answer that?", "I didn't catch that.", "I didn’t hear you.", "I missed that.",
  "I don't understand.", "I don’t know what to say.", "I'm lost.", "I'm stuck.", "I'm confused.", "I'm driving.", "I forgot what you asked.", "Read it again.", "Read that back.",
  "Read it back to me.", "Tell me again.", "Remind me.", "Explain.", "What's on the screen?", "What does it say?", "Which word?", "Are you waiting for me?", "Is there a question?",
  "Okay, what's the question again?", "Um, what was the question?", "Hang on, where are we?", "Can you repeat that?", "Could you say that again please?", "Come again?", "What now?",
  "What was I saying?", "What happened?", "What's wrong?", "What is it?", "Sum it up.", "Where are we up to?", "What are we doing?", "What was the question about?",
];

it.each(calls)("is a call for help, and no answer: %s", words => {
  expect(asksForHelp(words)).toBe(true);
  expect([parseAnswer(words)?.is, isButton(words), agreesToCancel(words), mayCancel(words)]).toEqual([undefined, false, false, false]);
});

it("is told at once of somebody who goes on and on", () => {
  const before = performance.now();
  for (const start of ["", "I do not know", "What do you", "What did I", "Say that", "Help", "Um", "I missed", "What word", "Tell me"]) {
    for (const again of [" now then", " what", " what what", " to me", " say", " it", " that", " back out", " again", " for me to", " wait a minute", " so", " how what why", " stuck on"]) asksForHelp(`${start}${again.repeat(9)} banana!`);
    asksForHelp(`${start}${" what".repeat(5000)}`);
  }
  // Not a race: a pattern that tries every way to read this wouldn't be done in years.
  expect(performance.now() - before).toBeLessThan(5000);
});

describe("is none", () => {
  it.each([
    "", "Yes.", "No.", "Okay.", "Send.", "Send it.", "Send it again.", "Discard.", "Dismiss that.", "Cancel.", "Stop.", "Go ahead.", "Try again.", "Try again please.", "Start.", "Keep.", "Clear.", "Leave it.", "Don’t send.",
    "Keep it going.", "Yes, cancel it.", "The first one.", "The last one.", "48.", "Ticket 48.", "Tea.", "Help desk.", "Help the reviewer.", "What we need.", "Say hello to the team.", "Run the tests again.",
    "Fix it.", "Send as a message.", "And now the weather.", "Do it again tomorrow.", "Read the logs.", "Wait.", "Now.",
  ])("%s", words => { expect(asksForHelp(words)).toBe(false); });
});
