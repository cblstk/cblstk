// "Notify this browser" on the Alerts page: asks the browser for permission and
// for its address at the push service, and posts that as a form. The form is
// hidden in the page until this script finds that the browser can do it.
"use strict";

(() => {
	const form = document.querySelector("[data-push-key]");
	if (!form || !("serviceWorker" in navigator) || !("PushManager" in window) || !("Notification" in window)) {
		return;
	}
	form.hidden = false;
	document.querySelector("[data-push-missing]").hidden = true;

	// explain is what to tell the user about err. Browsers say little when they
	// can't reach their maker's push service.
	const explain = (err) => err.name === "AbortError" ?
		"The browser can't reach its push service. Some browsers have none, or have it switched off in their settings. (" + err.message + ")" :
		err.message;

	const subscribe = async () => {
		// First, as Safari wants the click just before.
		if (await Notification.requestPermission() !== "granted") {
			throw new Error("The browser does not let the panel show notifications: allow it in the browser's settings for this page.");
		}
		await navigator.serviceWorker.register("/worker.js");
		const {pushManager} = await navigator.serviceWorker.ready;
		const options = {userVisibleOnly: true, applicationServerKey: form.dataset.pushKey};
		try {
			return await pushManager.subscribe(options);
		} catch (err) {
			// It has a subscription with another key: the panel's database is a new one.
			const old = await pushManager.getSubscription();
			if (err.name !== "InvalidStateError" || !old) {
				throw err;
			}
			await old.unsubscribe();
			return pushManager.subscribe(options);
		}
	};

	form.addEventListener("submit", async (event) => {
		event.preventDefault();
		const button = form.querySelector("button");
		const error = form.querySelector("[role=alert]");
		button.disabled = true;
		error.hidden = true;
		try {
			form.elements.subscription.value = JSON.stringify(await subscribe());
			form.submit();
		} catch (err) {
			error.textContent = explain(err);
			error.hidden = false;
		} finally {
			button.disabled = false;
		}
	});
})();
