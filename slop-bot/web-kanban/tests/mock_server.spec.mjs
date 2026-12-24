import { spawn } from "node:child_process";
import { once } from "node:events";
import { createInterface } from "node:readline";
import { fileURLToPath } from "node:url";
import { test, expect } from "../../../dev-tools/browser/fixture.mjs";

// In Node itself: Playwright, which loads the mocks for every other test,
// finds imports that Node doesn't.
test("npm run mock serves the sample tickets", async ({ isMobile }) => {
  test.skip(isMobile, "nothing here is the page's");
  const script = fileURLToPath(new URL("../mock/server.mjs", import.meta.url));
  const mock = spawn(process.execPath, [script], { env: { ...process.env, PORT: "0" }, stdio: ["ignore", "pipe", "inherit"] });
  try {
    const [line] = await Promise.race([
      once(createInterface({ input: mock.stdout }), "line"),
      once(mock, "exit").then(([code]) => {
        throw new Error(`the mock server exited with ${code}`);
      }),
    ]);
    const answer = await fetch(`${/http:\S+/.exec(line)[0]}/api/slopbot.v1.TicketService/ListTickets`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: "{}",
    });
    expect((await answer.json()).tickets.length).toBeGreaterThan(0);
  } finally {
    mock.kill();
  }
});
