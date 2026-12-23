import { fixture } from "./fixture.ts";
import { startVite } from "./proxy.ts";

const interrupted = new Promise<void>(resolve => {
  process.once("SIGINT", resolve);
  process.once("SIGTERM", resolve);
});
const box = fixture();
try {
  box.build();
  const daemon = await box.start();
  try {
    const server = await startVite(daemon.origin);
    try {
      box.cli("ticket", "create", "--title", "Example", "--repo", "sample", "--assign", "--status", "open");
      console.log("Slop-bot development server", server.origin + "/manage/");
      await interrupted;
    } finally {
      await server.close();
    }
  } finally {
    await daemon.stop();
  }
} finally {
  box.clean();
}
