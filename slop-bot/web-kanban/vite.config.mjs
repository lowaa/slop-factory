import { defineConfig } from "vite";
import { webConfig } from "./dev_server.mjs";

// The daemon serves the built UI on its own origin, so its calls are same-origin
// in production and need no proxy. In dev, forward them to a running daemon or
// to the mock server; VITE_API_PROXY overrides the target.
export default defineConfig(webConfig(process.env));
