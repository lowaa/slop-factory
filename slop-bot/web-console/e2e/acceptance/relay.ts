import { rmSync } from "node:fs";
import { connect, createServer, type NetConnectOpts } from "node:net";

// Passes connections from one address to another, each a loopback port or a
// Unix socket: relay.ts FROM TO [FROM TO]...
// A socket is how a network namespace with no way out is reached.
const where = (address: string): NetConnectOpts => /^\d+$/.test(address) ? { host: "127.0.0.1", port: Number(address) } : { path: address };

const pairs = process.argv.slice(2);
for (let i = 0; i < pairs.length; i += 2) {
  const [from, to] = [where(pairs[i]), where(pairs[i + 1])];
  if ("path" in from) rmSync(from.path, { force: true });
  createServer(socket => {
    const peer = connect(to);
    for (const [one, other] of [[socket, peer], [peer, socket]]) {
      one.on("error", () => other.destroy()).on("close", () => other.destroy());
    }
    socket.pipe(peer).pipe(socket);
  }).listen(from);
}

// In the namespace nobody is left to stop it once Slop Voice has gone.
const parent = process.ppid;
setInterval(() => { if (process.ppid !== parent) process.exit(); }, 200);
