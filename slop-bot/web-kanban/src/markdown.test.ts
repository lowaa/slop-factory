import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";

import { markdownElement } from "./markdown.ts";

// The hostile-input corpus is shared with web-console's MarkdownView suite
// (js-components/ui/src/markdown_view/hostile_inputs.json). Both suites
// read the same file and assert the same invariants, so loosening either
// renderer's policy fails its own suite. This is a test-only read across
// packages: web-kanban takes no @slop-factory/* dependency for it.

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

// npm runs this suite from the package root, so the shared corpus is
// addressed relative to it.
const corpus = JSON.parse(
  readFileSync(
    join(
      process.cwd(),
      "../../js-components/ui/src/markdown_view/hostile_inputs.json",
    ),
    "utf8",
  ),
) as { entries: Entry[] };

function render(input: string): HTMLElement {
  return markdownElement({ class: "markdown" }, input);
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
  // and no image from another site may survive as an image: only
  // /v1/attachments/ images are fetched.
  for (const anchor of root.querySelectorAll("a[href]")) {
    expect(anchor.getAttribute("href")).toMatch(/^(https?:|mailto:)/i);
    expect(anchor.getAttribute("target")).toBe("_blank");
    expect(anchor.getAttribute("rel") ?? "").toContain("noopener");
  }
  for (const img of root.querySelectorAll("img")) {
    expect(img.getAttribute("src")).toMatch(/^\/v1\/attachments\//);
  }
}

for (const entry of corpus.entries) {
  describe(`hostile input: ${entry.name}`, () => {
    it("leaves no executable or unsafe markup", () => {
      const root = render(entry.input);
      assertNoDanger(root);
      if (entry.text !== undefined) expect(root.textContent).toContain(entry.text);
    });

    if (entry.kind === "unsafeLink") {
      it("keeps the label as text, not as a link", () => {
        const root = render(entry.input);
        expect(root.textContent).toContain(entry.label);
        // The policy strips the href and leaves an inert anchor; what
        // must not survive is a link to the unsafe destination.
        expect(root.querySelector("a[href]")).toBeNull();
      });
    }

    if (entry.kind === "safeLink") {
      it("keeps the link, opened safely", () => {
        const root = render(entry.input);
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
          const root = render(entry.input);
          expect(root.querySelector("img")).toBeNull();
          const anchor = root.querySelector("a");
          expect(anchor?.getAttribute("href")).toBe(entry.href);
          expect(anchor?.textContent).toBe(entry.alt);
        });
      } else if (entry.safe === "attachment") {
        it("keeps the image", () => {
          const root = render(entry.input);
          const img = root.querySelector("img");
          expect(img?.getAttribute("src")).toBe(entry.src);
          expect(img?.getAttribute("alt")).toBe(entry.alt);
        });
      } else if (entry.safe === true) {
        it("turns the image into a link labelled with its alt text", () => {
          const root = render(entry.input);
          expect(root.querySelector("img")).toBeNull();
          const anchor = root.querySelector("a");
          expect(anchor?.getAttribute("href")).toBe(entry.src);
          expect(anchor?.textContent).toBe(entry.alt);
          expect(anchor?.getAttribute("target")).toBe("_blank");
          expect(anchor?.getAttribute("rel") ?? "").toContain("noopener");
        });
      } else {
        it("drops the image entirely", () => {
          // Unlike web-console, which shows the alt as a label, this
          // policy removes the whole element; the shared invariant is
          // that no image or link to the unsafe source survives.
          const root = render(entry.input);
          expect(root.querySelector("img")).toBeNull();
          expect(root.querySelector("a[href]")).toBeNull();
        });
      }
    }

    if (entry.kind === "benign") {
      it("still renders benign markdown", () => {
        const root = render(entry.input);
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
