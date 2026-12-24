import { defineConfig } from "vite";
import { webConfig } from "./dev_server.mjs";

// The daemon serves the built UI on its own origin, so its calls are same-origin
// in production and need no proxy. In dev, forward them to a running daemon or
// to the mock server; VITE_API_PROXY overrides the target.
const config = webConfig(process.env);

export default defineConfig({
  ...config,
  plugins: [
    ...config.plugins,
    {
      name: "slop-kanban-generated",
      apply: "build",
      generateBundle() {
        this.emitFile({
          type: "asset",
          fileName: ".gitattributes",
          source: "# npm run package in slop-bot/web-kanban (Vite)\n* linguist-generated=true\n",
        });
      },
    },
  ],
});
