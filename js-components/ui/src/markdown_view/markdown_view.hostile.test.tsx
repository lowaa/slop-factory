import { readFileSync } from "node:fs";
import { join } from "node:path";
import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import MarkdownView from "./markdown_view.tsx";

// The hostile-input corpus is shared with web-kanban's markdown suite
// (slop-bot/web-kanban/src/markdown.test.ts). Both suites read the same
// file and assert the same invariants, so loosening either renderer's
// policy fails its own suite. This is a test-only read across packages:
// web-console takes no dependency on web-kanban for it.

type Entry = {
  kind: "raw" | "unsafeLink" | "safeLink" | "image" | "benign";
  name: string;
  input: string;
  text?: string;
  label?: string;
  href?: string;
  alt?: string;
  src?: string;
  safe?: boolean | "attachment";
  nested?: boolean;
  heading?: string;
  strong?: string;
  codeText?: string;
};

const corpus = JSON.parse(
  readFileSync(join(process.cwd(), "src/markdown_view/hostile_inputs.json"), "utf8"),
) as { entries: Entry[] };

function renderMarkdown(input: string): HTMLElement {
  return render(<MarkdownView text={input} />).container;
}

// A scheme is dangerous when, after the whitespace and control characters
// browsers skip before a scheme, it is not one of the allowed ones. The
// parsers decode entities in destinations before the output is built, so
// the attribute value inspected here is already the decoded form.
const DANGEROUS_SCHEME = /^(?:javascript|data|vbscript|livescript|file|blob):/i;

// Browsers skip leading whitespace and control characters before a
// scheme, so the check must skip them too.
function stripLeadingWhitespace(value: string): string {
  let i = 0;
  while (i < value.length && value.charCodeAt(i) <= 0x20) i++;
  return value.slice(i);
}

function isDangerousUrl(value: string): boolean {
  return DANGEROUS_SCHEME.test(stripLeadingWhitespace(value));
}

const FORBIDDEN_TAGS =
  "script, iframe, object, embed, form, input, video, audio, source, style, base, link, meta, title, svg, math, frame, frameset";

function assertNoDanger(root: HTMLElement): void {
  expect(root.querySelector(FORBIDDEN_TAGS)).toBeNull();
  expect(root.querySelector("[style]")).toBeNull();
  for (const el of root.querySelectorAll("*")) {
    for (const attr of el.attributes) {
      expect(attr.name).not.toMatch(/^on/i);
      if (["href", "src", "action", "data", "poster"].includes(attr.name)) {
        expect(isDangerousUrl(attr.value)).toBe(false);
      }
    }
  }
  // Every anchor that survives must be an allowed scheme opened safely,
  // and this renderer never fetches an image, so no <img> may appear.
  for (const anchor of root.querySelectorAll("a[href]")) {
    expect(anchor.getAttribute("href")).toMatch(/^(https?:|mailto:)/i);
    expect(anchor.getAttribute("target")).toBe("_blank");
    expect(anchor.getAttribute("rel") ?? "").toContain("noopener");
  }
  expect(root.querySelector("img")).toBeNull();
}

for (const entry of corpus.entries) {
  describe(`hostile input: ${entry.name}`, () => {
    it("leaves no executable or unsafe markup", () => {
      const root = renderMarkdown(entry.input);
      assertNoDanger(root);
      if (entry.text !== undefined) expect(root.textContent).toContain(entry.text);
    });

    if (entry.kind === "unsafeLink") {
      it("keeps the label as text, not as a link", () => {
        const root = renderMarkdown(entry.input);
        expect(root.textContent).toContain(entry.label);
        expect(root.querySelector("a[href]")).toBeNull();
      });
    }

    if (entry.kind === "safeLink") {
      it("keeps the link, opened safely", () => {
        const root = renderMarkdown(entry.input);
        const anchor = root.querySelector("a");
        expect(anchor?.getAttribute("href")).toBe(entry.href);
        expect(anchor?.textContent).toBe(entry.label);
        expect(anchor?.getAttribute("target")).toBe("_blank");
        expect(anchor?.getAttribute("rel") ?? "").toContain("noopener");
      });
    }

    if (entry.kind === "image") {
      if (entry.nested) {
        it("keeps the outer link and the alt text, not the image", () => {
          const root = renderMarkdown(entry.input);
          expect(root.querySelector("img")).toBeNull();
          const anchor = root.querySelector("a");
          expect(anchor?.getAttribute("href")).toBe(entry.href);
          expect(anchor?.textContent).toBe(entry.alt);
        });
      } else if (entry.safe === true) {
        it("keeps the image as a link, never fetching it", () => {
          const root = renderMarkdown(entry.input);
          const anchor = root.querySelector("a");
          expect(anchor?.getAttribute("href")).toBe(entry.src);
          expect(anchor?.textContent).toBe(entry.alt);
        });
      } else {
        it("shows only the alt text", () => {
          // Attachment images are not http(s) URLs either, so they take
          // the same label-only path as unsafe sources here; web-kanban
          // renders them as real images instead.
          const root = renderMarkdown(entry.input);
          expect(root.querySelector("a[href]")).toBeNull();
          expect(root.textContent).toContain(entry.alt);
        });
      }
    }

    if (entry.kind === "benign") {
      it("still renders benign markdown", () => {
        const root = renderMarkdown(entry.input);
        if (entry.heading !== undefined) {
          expect(root.querySelector("h1")?.textContent).toBe(entry.heading);
        }
        if (entry.strong !== undefined) {
          expect(root.querySelector("strong")?.textContent).toBe(entry.strong);
        }
        if (entry.codeText !== undefined) {
          expect(root.querySelector("pre, code")?.textContent).toContain(entry.codeText);
        }
      });
    }
  });
}
