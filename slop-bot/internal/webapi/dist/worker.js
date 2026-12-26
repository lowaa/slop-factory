// Vite supplies exact hashed URLs. An update waits for the last tab to
// close so the old app keeps its own assets until the new set is ready.
const prefix = "slop-bot-static-";
const version = prefix + "6c740ee2076c88ed3bdc665ecc9bbbb4b2cb32159f312f45de2a178d3c3a78eb";
const assets = new Set(["assets/index-CoxDZRWP.js","assets/index-DHXWOl6R.css","assets/pages-BlshWNbE.js","assets/pages-CLCx8lFh.css"].map(path => new URL(path, self.location).href));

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
