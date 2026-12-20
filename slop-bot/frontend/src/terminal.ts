import { Terminal } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import "@xterm/xterm/css/xterm.css";
import { client } from "./queries";

interface Options {
  agent: string;
  mode: "join" | "handover";
  host: HTMLElement;
  signal: AbortSignal;
  status: (text: string) => void;
  size: (text: string) => void;
  finish: (message: string) => void;
}

const lost = "Connection lost. Check control before reconnecting.";
const refused = "Control unavailable. Check the current worker.";
const outcomes: Record<string, string> = {
  resumed: "Control returned. Worker resumed.",
  finished: "Control returned. Worker finished.",
  ended: "Worker ended.",
};

export async function connectTerminal(options: Options) {
  const { agent, host, signal, mode, finish, status } = options;
  const offer = await client.getTerminal({ agent, prepare: true }, { signal, timeoutMs: 10000 });
  if (signal.aborted) return undefined;
  if (!offer.protocol || offer.mode !== mode) {
    finish(refused);
    return undefined;
  }

  const socket = new WebSocket("/terminal/" + encodeURIComponent(agent), offer.protocol);
  socket.binaryType = "arraybuffer";
  signal.addEventListener("abort", () => socket.close(), { once: true });
  const { term, fit } = display(host, signal);
  const observer = new ResizeObserver(resize);
  let ready = false;
  let detaching = false;
  signal.addEventListener("abort", () => observer.disconnect(), { once: true });
  term.onKey(({ key }) => input(key));

  function send(data: string | Uint8Array<ArrayBuffer>) {
    if (!signal.aborted && socket.readyState === WebSocket.OPEN) socket.send(data);
  }

  function input(text: string) {
    if (ready && text) send(new TextEncoder().encode(text));
  }

  function resize() {
    const dims = fit.proposeDimensions();
    if (!ready || !dims) return;
    const cols = Math.min(500, dims.cols);
    const rows = Math.min(500, dims.rows);
    term.resize(cols, rows);
    send(JSON.stringify({ cols, rows }));
    options.size(cols + " × " + rows);
  }

  function end(message: string) {
    ready = false;
    if (!signal.aborted) finish(message);
  }

  socket.addEventListener("close", () => end(lost), { signal });
  socket.addEventListener("message", ({ data }) => {
    if (data instanceof ArrayBuffer) {
      if (ready) term.write(new Uint8Array(data));
      return;
    }
    try {
      const update = JSON.parse(data);
      switch (update.state) {
        case "attaching":
          if (!detaching) status(mode === "join" ? "Joining live…" : "Waiting for the turn to finish…");
          return;
        case "attached":
          if (detaching) return;
          ready = true;
          status("This tab has control");
          observer.observe(host);
          return;
        default: end(finalStatus(update, detaching));
      }
    } catch {
      end(lost);
    }
  }, { signal });

  return {
    input,
    focus: () => term.focus(),
    detach() {
      ready = false;
      detaching = true;
      if (socket.readyState !== WebSocket.OPEN) return end("Attachment cancelled.");
      status("Returning control…");
      send("detach");
    },
  };
}

function finalStatus(update: { state: string; result: string }, detaching: boolean) {
  switch (update.state) {
    case "refused": return detaching ? "Attachment cancelled." : refused;
    case "stopping": return "Daemon stopping. Control returns after lease expiry.";
    case "detached": return outcomes[update.result] ?? "Detached.";
    case "failed": return "Terminal failed. " + (outcomes[update.result] ?? "Check worker status.");
    default: return lost;
  }
}

function display(host: HTMLElement, signal: AbortSignal) {
  const term = new Terminal({
    screenReaderMode: true, scrollback: 1000, logLevel: "off", fontSize: 14,
    linkHandler: { activate() {} },
  });
  signal.addEventListener("abort", () => term.dispose(), { once: true });
  // Output is untrusted. Consume hyperlinks and clipboard operations, and
  // never wire onData (which includes terminal-generated replies) to the PTY.
  for (const id of [8, 52]) term.parser.registerOscHandler(id, () => true);
  const fit = new FitAddon();
  term.loadAddon(fit);
  openWithStyles(term, host);
  term.attachCustomKeyEventHandler(event => event.key !== "Tab" &&
    !((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === "v"));
  return { term, fit };
}

// xterm creates all three style elements synchronously in open(). Its
// documentOverride misses the viewport, which uses window.document.
function openWithStyles(term: Terminal, host: HTMLElement) {
  const nonce = document.querySelector<HTMLMetaElement>('meta[name="terminal-style"]')?.nonce;
  if (!nonce) return term.open(host);
  const original = Object.getOwnPropertyDescriptor(document, "createElement");
  const create = document.createElement.bind(document);
  try {
    document.createElement = new Proxy(create, {
      apply(target, receiver, args) {
        const node = Reflect.apply(target, receiver, args);
        if (node instanceof HTMLStyleElement) node.nonce = nonce;
        return node;
      },
    });
    term.open(host);
  } finally {
    if (original) Object.defineProperty(document, "createElement", original);
    else Reflect.deleteProperty(document, "createElement");
  }
}
