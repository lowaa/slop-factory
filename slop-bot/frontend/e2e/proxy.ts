import { createServer as createHTTPServer } from "node:http";
import { once } from "node:events";
import { createServer, type ProxyOptions } from "vite";

// Translate only requests from the exact loopback origin Vite bound.
// Vite also calls bypass on upgrades, before opening the target socket.
export async function startVite(target: string) {
  const proxy: ProxyOptions = {
    target, changeOrigin: true, ws: true,
    bypass(req, res) {
      const host = `127.0.0.1:${req.socket.localPort}`;
      const { origin, "sec-fetch-site": site } = req.headers;
      // Browsers omit Origin on same-origin media GETs.
      const media = res && req.url?.startsWith("/media/") && req.method === "GET"
        && !origin && site === "same-origin";
      if (req.headers.host !== host || (site !== undefined && site !== "same-origin")
        || (!media && origin !== `http://${host}`)) return false;
      req.headers.origin = target;
      return undefined;
    },
  };
  const http = createHTTPServer();
  const server = await createServer({
    server: {
      middlewareMode: { server: http }, ws: { server: http }, cors: false,
      proxy: { "^/(api|media|terminal)/": proxy },
    },
  });
  http.on("request", server.middlewares);
  http.listen(0, "127.0.0.1");
  await once(http, "listening");
  const address = http.address();
  if (!address || typeof address === "string") throw new Error("Missing Vite port");
  return {
    origin: `http://127.0.0.1:${address.port}`,
    async close() {
      http.close();
      await server.close();
    },
  };
}
