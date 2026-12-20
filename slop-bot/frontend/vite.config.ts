import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

export default defineConfig({
  plugins: [react(), {
    name: "slop-bot-worker",
    apply: "build",
    generateBundle(_, bundle) {
      // Keep lazy terminal code and styles out of the install download.
      const assets = JSON.stringify(Object.values(bundle).flatMap(item =>
        item.type === "chunk" && item.isEntry ? [item.fileName].concat(Array.from(item.viteMetadata!.importedCss)) : [],
      ).toSorted());
      const source = readFileSync(new URL("./worker.js", import.meta.url), "utf8").replace("__ASSETS__", assets);
      const version = createHash("sha256").update(source).digest("hex");
      this.emitFile({ type: "asset", fileName: "worker.js", source: source.replace("__VERSION__", version) });
      this.emitFile({ type: "asset", fileName: ".gitattributes", source: "# npm run package in slop-bot/frontend (Vite)\n* linguist-generated=true\n" });
    },
  }],
  // Generated clients must use the app runtime even with the generator installed.
  resolve: { dedupe: ["@bufbuild/protobuf"] },
  server: { host: "127.0.0.1" },
  test: {
    environment: "jsdom",
    setupFiles: ["./src/test/setup.ts"],
    css: false,
  },
});
