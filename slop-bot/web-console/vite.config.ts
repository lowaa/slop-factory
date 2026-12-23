import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

export default defineConfig({
  plugins: [react(), {
    name: "slop-bot-worker",
    apply: "build",
    generateBundle(_, bundle) {
      // The console's entry and what it imports statically, with their
      // styles: lazy terminal code and the landing page's own stay out of
      // the install download.
      const chunks = new Map(Object.values(bundle).flatMap(item => item.type === "chunk" ? [[item.fileName, item]] : []));
      const files = new Set<string>();
      const visit = (name: string) => {
        const chunk = chunks.get(name);
        if (!chunk || files.has(name)) return;
        files.add(name);
        for (const css of chunk.viteMetadata!.importedCss) files.add(css);
        for (const next of chunk.imports) visit(next);
      };
      for (const chunk of chunks.values()) if (chunk.isEntry && chunk.name === "index") visit(chunk.fileName);
      const assets = JSON.stringify(Array.from(files).toSorted());
      const source = readFileSync(new URL("./worker.js", import.meta.url), "utf8").replace("__ASSETS__", assets);
      const version = createHash("sha256").update(source).digest("hex");
      this.emitFile({ type: "asset", fileName: "worker.js", source: source.replace("__VERSION__", version) });
      this.emitFile({ type: "asset", fileName: ".gitattributes", source: "# npm run package in slop-bot/web-console (Vite)\n* linguist-generated=true\n" });
    },
  }],
  build: {
    rollupOptions: {
      input: {
        index: fileURLToPath(new URL("./index.html", import.meta.url)),
        landing: fileURLToPath(new URL("./landing.html", import.meta.url)),
      },
    },
  },
  // Generated clients must use the app runtime even with the generator installed.
  resolve: { dedupe: ["@bufbuild/protobuf"] },
  server: { host: "127.0.0.1" },
  test: {
    environment: "jsdom",
    setupFiles: ["./src/test/setup.ts"],
    css: false,
  },
});
