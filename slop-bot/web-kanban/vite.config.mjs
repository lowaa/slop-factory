import { readFileSync } from "node:fs";
import { defineConfig } from "vite";
import { webConfig } from "./dev_server.mjs";

// The daemon serves the built UI on its own origin, so its calls are same-origin
// in production and need no proxy. In dev, forward them to a running daemon or
// to the mock server; VITE_API_PROXY overrides the target.
const config = webConfig(process.env);

const themeBootUrl = new URL("./src/theme_boot.js", import.meta.url);

// One source for the theme key and resolution: the app imports theme_boot.js,
// and the page gets the same code as a blocking same-origin script before first
// paint (the daemon's CSP allows script-src 'self', not inline scripts).
function themeBootSource() {
  const source = readFileSync(themeBootUrl, "utf8");
  return `${source.replace(/^export\s+/gm, "").trim()}\napplyTheme(readStoredTheme());\n`;
}

const themeBoot = {
  name: "slop-theme-boot",
  transformIndexHtml: {
    order: "post",
    handler(html) {
      return {
        html,
        tags: [{ tag: "script", attrs: { src: "./theme.js" }, injectTo: "head-prepend" }],
      };
    },
  },
  configureServer(server) {
    server.middlewares.use((req, res, next) => {
      const path = (req.url ?? "").split("?")[0];
      if (path !== "/theme.js" && path !== "/kanban/theme.js") {
        next();
        return;
      }
      res.setHeader("Content-Type", "text/javascript; charset=utf-8");
      res.setHeader("Cache-Control", "no-store");
      res.end(themeBootSource());
    });
  },
  generateBundle() {
    this.emitFile({ type: "asset", fileName: "theme.js", source: themeBootSource() });
  },
};

export default defineConfig({
  ...config,
  plugins: [
    themeBoot,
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
