// swarmroom's service worker. It exists so browsers offer to install swarmroom as an app; it
// caches nothing (swarmroom is live data, and a stale copy would only confuse), so every request
// goes to the network as if there were no worker.
self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('activate', e => e.waitUntil(self.clients.claim()));
self.addEventListener('fetch', () => {});
