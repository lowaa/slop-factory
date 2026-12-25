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
// noopener. An image from another site is a request to a place the author
// chose, not the reader, so it is never fetched: it becomes a link labelled
// with its alt text, as web-console's ImageAsLink does. Only
// /v1/attachments/ images are fetched.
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
  for (const image of Array.from(tpl.content.querySelectorAll("img"))) {
    const src = image.getAttribute("src") ?? "";
    const alt = image.getAttribute("alt") ?? "";
    if (src.startsWith("/v1/attachments/")) {
      image.setAttribute("loading", "lazy");
      continue;
    }
    if (!/^https?:\/\//i.test(src)) {
      image.remove();
      continue;
    }
    // Inside a link the alt text is enough: a second anchor would nest.
    if (image.closest("a")) {
      image.replaceWith(document.createTextNode(alt));
      continue;
    }
    if (!alt) {
      image.remove();
      continue;
    }
    const link = document.createElement("a");
    link.setAttribute("href", src);
    link.setAttribute("title", src);
    link.append(document.createTextNode(alt));
    image.replaceWith(link);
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
