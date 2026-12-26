import { afterAll, beforeAll, expect, it } from "vitest";
import { PhoneBench } from "./phone";

let bench: PhoneBench;
beforeAll(async () => { bench = await PhoneBench.start(); }, 30_000);
afterAll(() => bench.close());

it("swells with what the microphone hears, but not for someone who asked for less motion", async () => {
  const { page } = await bench.open("voice", "Conversation");
  await page.getByRole("button", { name: "Hold to talk" }).waitFor();
  await page.evaluate(async () => {
    window.bench.chat.give({ kind: "status", status: "live" });
    await window.bench.connect();
    await window.bench.handsFree();
  });
  const microphone = page.getByRole("button", { name: "Mute" });
  const pulse = microphone.locator("span");
  const width = () => pulse.evaluate(node => node.getBoundingClientRect().width);
  const hears = (level: number) => page.evaluate(loud => window.bench.hear(loud), level);
  await hears(0);
  await expect.poll(width).toBeCloseTo(48, 0);
  await hears(20_000);
  await expect.poll(width).toBeGreaterThan(60);

  await page.emulateMedia({ reducedMotion: "reduce" });
  expect(await pulse.isVisible()).toBe(false);
  expect(await page.getByRole("meter", { name: "Microphone level" }).isVisible()).toBe(true);
});
