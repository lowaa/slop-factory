import { isIP } from "node:net";

// The dev and preview servers forward /v1 to the daemon, which gives whoever
// reaches it developer access. The daemon refuses requests from other websites
// by their Origin and Host, and forwarding replaces both, so the same check is
// made here first.

const LOOPBACK = new Set(["localhost", "127.0.0.1", "[::1]"]);
// Names only a local network can give a machine. Any other name could be a
// website's, pointed at this machine to get past the check (DNS rebinding).
const LOCAL_SUFFIXES = [".localhost", ".local", ".lan", ".internal", ".home.arpa"];

// Reads SLOP_WEB_NETWORK: unset or 0 is this machine only, 1 the network, and
// anything else the network with those extra names, comma-separated.
export function networkAccess(value = "") {
  const setting = value.trim().toLowerCase();
  if (["", "0", "false", "no", "off"].includes(setting)) return { open: false, names: [] };
  const names = setting.split(",").map((name) => name.trim()).filter(Boolean);
  return { open: true, names: names.filter((name) => !["1", "true", "yes", "on"].includes(name)) };
}

export function allowedHost(header, access) {
  const host = hostname(header);
  if (!host) return false;
  if (LOOPBACK.has(host)) return true;
  if (!access.open) return false;
  return (
    isIP(host.replace(/^\[|\]$/g, "")) !== 0 ||
    !host.includes(".") ||
    LOCAL_SUFFIXES.some((suffix) => host.endsWith(suffix)) ||
    access.names.includes(host)
  );
}

function hostname(header) {
  try {
    const url = new URL(`http://${header}`);
    // Anything beyond host and port means the header wasn't one.
    return header && url.host === header.toLowerCase().replace(/:80$/, "") ? url.hostname : "";
  } catch {
    return "";
  }
}

// Why the request is refused, or "" when it is the page's own.
export function refusal({ headers }, access) {
  if (!allowedHost(headers.host, access)) {
    return access.open
      ? `This server doesn't answer to the name ${JSON.stringify(headers.host ?? "")}. Add it to SLOP_WEB_NETWORK, or use the machine's address.`
      : "This server is for this machine only. Set SLOP_WEB_NETWORK=1 to open it to your network.";
  }
  const site = headers["sec-fetch-site"];
  // A link from another site may open the page itself, but nothing else.
  const opensPage = headers["sec-fetch-mode"] === "navigate" && headers["sec-fetch-dest"] === "document";
  if (site && site !== "same-origin" && site !== "none" && !opensPage) return "Requests from other sites are refused.";
  if (headers.origin === undefined) return "";
  // Host and port, not the scheme: behind a TLS proxy the page is https and
  // this server can't tell. Nothing else can serve a page on its own port.
  try {
    if (new URL(headers.origin).host === new URL(`http://${headers.host}`).host) return "";
  } catch {
    // "null" and the like: not this page.
  }
  return "Requests from other sites are refused.";
}

function guard(access) {
  const install = (server) => {
    server.middlewares.use((req, res, next) => {
      const why = refusal(req, access);
      if (!why) {
        next();
        return;
      }
      res.writeHead(403, { "Content-Type": "text/plain; charset=utf-8" });
      res.end(`${why}\n`);
    });
  };
  return { name: "slop-web-guard", configureServer: install, configurePreviewServer: install };
}

export function webConfig(env, daemon = "http://127.0.0.1:8787") {
  const access = networkAccess(env.SLOP_WEB_NETWORK);
  const mock = env.VITE_API_PROXY;
  const target = mock || daemon;
  const proxy = {
    "/v1": {
      target,
      changeOrigin: true,
      // The daemon mounts the kanban REST API under /kanban/v1/; a mock
      // server set through VITE_API_PROXY keeps its own /v1 paths. Uploaded
      // image GETs stay on /v1/attachments/ (the daemon's legacy web handler).
      ...(mock
        ? {}
        : {
            rewrite: (path) =>
              path.startsWith("/v1/attachments/") ? path : path.replace(/^\/v1/, "/kanban/v1"),
          }),
      configure: (server) => {
        // The guard has checked it against the page's own address. The daemon
        // checks it against its own.
        server.on("proxyReq", (request) => {
          if (request.getHeader("origin")) request.setHeader("Origin", new URL(target).origin);
        });
      },
    },
  };
  const server = {
    host: access.open ? "0.0.0.0" : "127.0.0.1",
    proxy,
    // The guard's to decide, and it knows more names. Vite still asks for its
    // own token before it opens a hot-reload socket.
    allowedHosts: access.open ? true : [],
    cors: false,
  };
  return {
    // Served under /kanban/ on the daemon; relative asset URLs work at / too.
    base: "./",
    plugins: [guard(access)],
    server: { ...server, port: 5173 },
    preview: { ...server, port: 4173 },
  };
}
