// Vite supplies exact hashed URLs. An update waits for the last tab to
// close so the old app keeps its own assets until the new set is ready.
const prefix = "slop-bot-static-";
<<<<<<< HEAD
const version = prefix + "5e9fa4a979cda9c896e11783e0cf90956738682c6e014d1d9c02588bd4c8ee4e";
const assets = new Set(["assets/index-DuLzapYs.js","assets/index-Xfr3giay.css","assets/pages-f8ghUFZ9.css","assets/pages-hF71k0HG.js"].map(path => new URL(path, self.location).href));
=======
const version = prefix + "2f4103ecd86ebfdaecd23c4016ad7b2c4bc152871df85144347e949e4d85c922";
const assets = new Set(["assets/index-C1DNPdgz.js","assets/index-D71COwU4.css","assets/pages-TV0JA5m1.js","assets/pages-f8ghUFZ9.css"].map(path => new URL(path, self.location).href));
>>>>>>> 0fe01675 (slop-bot: package the web console)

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
