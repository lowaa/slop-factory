// Vite supplies exact hashed URLs. An update waits for the last tab to
// close so the old app keeps its own assets until the new set is ready.
const prefix = "slop-bot-static-";
const version = prefix + "2d927761a3f56cce37bd57cc92b09c34427ee5c631831d329f1fd9eb9a9cd3fe";
const assets = new Set(["assets/index-B6IlGayh.js","assets/index-Bw9fA-pf.css"].map(path => new URL(path, self.location).href));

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
