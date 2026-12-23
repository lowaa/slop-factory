// Vite supplies exact hashed URLs. An update waits for the last tab to
// close so the old app keeps its own assets until the new set is ready.
const prefix = "slop-bot-static-";
const version = prefix + "817a570a1799d1ecd15f8eefb45e89c54d7dcd5a308c4670c188f84051b3bfb3";
const assets = new Set(["assets/index-BbpqrKxp.js","assets/index-nFwytf4A.css","assets/pages-7eHqhzUV.js","assets/pages-f8ghUFZ9.css"].map(path => new URL(path, self.location).href));

self.addEventListener("install", event => {
  event.waitUntil(caches.open(version).then(cache => cache.addAll([...assets])));
});

self.addEventListener("activate", event => {
  event.waitUntil(caches.keys().then(names => Promise.all(
    names.filter(name => name.startsWith(prefix) && name !== version).map(name => caches.delete(name)),
  )));
});

self.addEventListener("fetch", event => {
  const { request } = event;
  if (request.method !== "GET" || !assets.has(request.url)) return;
  event.respondWith(caches.match(request, { cacheName: version }).then(hit => hit || fetch(request)));
});
