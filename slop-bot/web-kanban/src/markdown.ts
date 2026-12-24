import DOMPurify from "dompurify";
import { marked } from "marked";
import { h, type DomProps } from "./dom";
import "./markdown.scss";

marked.setOptions({ gfm: true, breaks: false });

const SAFE_LINK = /^(https?:|mailto:)/i;

// What markdown makes, and the HTML people write in it. The text is anyone's
// who can write a ticket, so it gets nothing that could lay it over the page
// (style, class, popovers, dialogs) or pass for a part of it (id, name, data-*).
const TAGS = `
  h1 h2 h3 h4 h5 h6 p br hr blockquote pre code div span
  ul ol li dl dt dd table thead tbody tr th td
  a img strong em b i u s del ins mark kbd sub sup details summary
`
  .trim()
  .split(/\s+/);
const ATTRIBUTES = ["href", "src", "alt", "title", "align", "start", "colspan", "rowspan", "open"];

// Render a ticket description or comment as sanitized GitHub-flavoured
// markdown. Only http(s)/mailto links survive, and they open in a new tab with
// noopener.
function renderMarkdown(source: string): DocumentFragment {
  const raw = marked.parse(source, { async: false, gfm: true, breaks: false });
  const clean = DOMPurify.sanitize(raw, {
    ALLOWED_TAGS: TAGS,
    ALLOWED_ATTR: ATTRIBUTES,
    ALLOW_DATA_ATTR: false,
    ALLOW_ARIA_ATTR: false,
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
