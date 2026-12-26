import { expect, it } from "vitest";
import { mayBeStop, spokenOrder } from "./spoken_order";

it.each(["Cancel the turn.", "Stop the turn, please.", "cancel this turn", "Cancel turn", "Stop the current turn!"])("takes %j for a cancellation", text => {
  expect(spokenOrder(text)).toBe("cancel");
});

it.each(["Stop.", "Stop, stop talking.", "Cancel", "Quiet, please.", "Be quiet."])("takes %j for no more than silence", text => {
  expect(spokenOrder(text)).not.toBe("cancel");
});

it.each(["Stop", "Cancel.", "Stop talking.", "Quiet!"])("keeps %j from the agent", text => {
  expect(spokenOrder(text)).toBe("quiet");
});

it.each(["Cancel ticket 4.", "Stop the server.", "Don't cancel the turn.", "Cancel the turn on ticket 4.", "Turn", "Stop 4", "Cancel turn 4.", "", "取消"])("leaves %j to the agent", text => {
  expect(spokenOrder(text)).toBeUndefined();
});

it.each(["Give me more detail.", "More details, please.", "give me more detail"])("takes %j for more of the last reply", text => {
  expect(spokenOrder(text)).toBe("detail");
});

it.each(["Give me more detail about the migration.", "More detail on ticket 4"])("leaves %j to the agent", text => {
  expect(spokenOrder(text)).toBeUndefined();
});

it.each(["Start talking.", "start speaking", "Start reading, please."])("takes %j for a misheard stop, whatever it is part of", text => {
  expect(mayBeStop(text, true)).toBe(true);
  expect(mayBeStop(text, false)).toBe(true);
});

it("takes a bare start for one only if nothing went before it", () => {
  expect(mayBeStop("Start.", true)).toBe(true);
  expect(mayBeStop("Start.", false)).toBe(false);
});

it.each(["Start the build.", "Start it.", "Start talking to the server.", "Start one.", "Restart.", "Stop.", "Go.", ""])("doesn't take %j for one", text => {
  expect(mayBeStop(text, true)).toBe(false);
});
