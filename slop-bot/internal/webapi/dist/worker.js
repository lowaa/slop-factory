// Vite supplies exact hashed URLs. An update waits for the last tab to
// close so the old app keeps its own assets until the new set is ready.
const prefix = "slop-bot-static-";
const version = prefix + "5d8c6e7acab0e577d3f6775cd43ac78e729e1eae4e2dc9f885ee675e4a2fb4a5";
const assets = new Set(["assets/index-BSijoeOV.css","assets/index-DQ2cTbeK.js","assets/pages-CLCx8lFh.css","assets/pages-DTFOtah2.js"].map(path => new URL(path, self.location).href));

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
