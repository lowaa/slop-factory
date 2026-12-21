import { defineConfig } from "vite";

// The daemon serves the built UI on its own origin, so /v1 is same-origin in
// production and needs no proxy. In dev, forward /v1 to a running daemon or
// to the mock server; VITE_API_PROXY overrides the target.
const apiProxy = process.env.VITE_API_PROXY || "http://127.0.0.1:8787";

const proxy = {
  "/v1": { target: apiProxy, changeOrigin: true },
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