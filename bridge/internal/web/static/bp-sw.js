// behalfd backup push service worker (scope /bp/). The notification tag is
// the payload link, the same string gnotif's sw.js uses as tag for the same
// approval, so whichever arrives second replaces the first.
"use strict";

self.addEventListener("install", () => self.skipWaiting());
self.addEventListener("activate", (event) => event.waitUntil(self.clients.claim()));

// sameOrigin keeps only links on this origin, as a path.
function sameOrigin(link) {
  try {
    const u = new URL(link, self.location.origin);
    if (u.origin === self.location.origin) {
      return u.pathname + u.search;
    }
  } catch {}
  return "/notify";
}

self.addEventListener("push", (event) => {
  let p = {};
  try {
    p = event.data ? event.data.json() : {};
  } catch {}
  const raw = typeof p.link === "string" ? p.link : "";
  const link = sameOrigin(raw);
  event.waitUntil(
    self.registration.showNotification(typeof p.title === "string" ? p.title : "Behalf", {
      body: typeof p.body === "string" ? p.body : "",
      tag: link === raw ? raw : link,
      data: { link },
    }),
  );
});

self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  const link = sameOrigin(event.notification.data && event.notification.data.link);
  event.waitUntil(
    (async () => {
      const windows = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
      for (const w of windows) {
        if (new URL(w.url).origin === self.location.origin && "navigate" in w) {
          await w.focus();
          try {
            await w.navigate(link);
          } catch {}
          return;
        }
      }
      await self.clients.openWindow(link);
    })(),
  );
});
