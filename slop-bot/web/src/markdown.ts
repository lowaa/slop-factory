import DOMPurify from "dompurify";
import { marked } from "marked";
import { h, type DomProps } from "./dom";
import "./markdown.scss";

marked.setOptions({ gfm: true, breaks: false });

const SAFE_LINK = /^(https?:|mailto:)/i;

// Render a ticket description or comment as sanitized GitHub-flavoured
// markdown. Raw HTML is stripped by DOMPurify; only http(s)/mailto links
// survive, and they open in a new tab with noopener.
export function renderMarkdown(source: string): DocumentFragment {
  const raw = marked.parse(source, { async: false, gfm: true, breaks: false }) as string;
  const clean = DOMPurify.sanitize(raw, {
    USE_PROFILES: { html: true },
    FORBID_TAGS: ["iframe", "form", "input", "button", "style", "script"],
  });
  const tpl = document.createElement("template");
  tpl.innerHTML = clean;
  for (const image of tpl.content.querySelectorAll("img")) {
    const src = image.getAttribute("src") ?? "";
    if (!/^(\/v1\/attachments\/|https?:\/\/)/i.test(src)) {
      image.remove();
      continue;
    }
    image.setAttribute("loading", "lazy");
  }
  for (const link of tpl.content.querySelectorAll("a")) {
    const href = link.getAttribute("href") ?? "";
    if (!SAFE_LINK.test(href)) {
      link.removeAttribute("href");
      continue;
    }
    link.setAttribute("target", "_blank");
    link.setAttribute("rel", "noopener noreferrer");
  }
  return tpl.content;
}

export function markdownElement(props: DomProps, source: string): HTMLElement {
  const el = h("div", props);
  el.append(renderMarkdown(source));
  return el;
}
