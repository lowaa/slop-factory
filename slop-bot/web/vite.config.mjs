import { defineConfig } from "vite";

// The daemon serves the built UI on its own origin, so /v1 is same-origin in
// production and needs no proxy. In dev, forward /v1 to a running daemon or
// to the mock server; VITE_API_PROXY overrides the target.
const customProxy = process.env.VITE_API_PROXY;
const apiProxy = customProxy || "http://127.0.0.1:8787";

const proxy = {
  "/v1": {
    target: apiProxy,
    changeOrigin: true,
    // The daemon mounts the kanban REST API under /kanban/v1/; a mock
    // server set through VITE_API_PROXY keeps its own /v1 paths. Uploaded
    // image GETs stay on /v1/attachments/ (the daemon's legacy web handler).
    // The daemon checks Origin against Host, so present the backend as the
    // origin instead of the browser's Vite origin.
    ...(customProxy
      ? {}
      : {
          rewrite: (path) =>
            path.startsWith("/v1/attachments/") ? path : path.replace(/^\/v1/, "/kanban/v1"),
          configure: (server) => {
            server.on("proxyReq", (proxyReq) => {
              proxyReq.setHeader("Origin", apiProxy);
            });
          },
        }),
  },
};

export default defineConfig({
  // Served under /kanban/ on the daemon; relative asset URLs work at / too.
  base: "./",
  server: {
    host: "0.0.0.0",
    port: 5173,
    proxy,
  },
  preview: {
    host: "0.0.0.0",
    port: 4173,
    proxy,
  },
});
