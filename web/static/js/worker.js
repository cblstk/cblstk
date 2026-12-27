// The panel's service worker, which the browser runs when an alert comes, also
// with the panel closed. alerts.js registers it. It does nothing else: pages
// come from the panel, never from a cache.
"use strict";

self.addEventListener("push", (event) => {
	const {title, text} = event.data.json();
	event.waitUntil(self.registration.showNotification(title, {body: text, icon: "/static/icon-192.png"}));
});

self.addEventListener("notificationclick", (event) => {
	event.notification.close();
	event.waitUntil(self.clients.openWindow("/"));
});
