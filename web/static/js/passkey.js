// Passkeys, on the login and Security pages: passes the panel's options to the
// browser, which asks the user's device, and posts the device's answer as a
// form. What needs this script or a browser with passkeys is hidden in the
// page until it runs.
"use strict";

(() => {
	const passkeys = window.PublicKeyCredential;
	if (typeof passkeys?.parseCreationOptionsFromJSON !== "function" ||
		typeof passkeys.parseRequestOptionsFromJSON !== "function") {
		return;
	}
	for (const el of document.querySelectorAll("[data-passkey]")) {
		el.hidden = false;
	}
	for (const el of document.querySelectorAll("[data-passkey-missing]")) {
		el.hidden = true;
	}

	// explain is what to tell the user about err. The browser's own texts for
	// these two say little.
	const explain = (err) => {
		switch (err.name) {
		case "NotAllowedError":
			return "It was canceled or took too long: try again.";
		case "InvalidStateError":
			return "This device already has a passkey of yours.";
		}
		return err.message;
	};

	// answer posts the form matching selector with the credential that ask
	// gets, or says in the form why there is none.
	const answer = (selector, ask) => {
		const form = document.querySelector(selector);
		form?.addEventListener("submit", async (event) => {
			event.preventDefault();
			const button = form.querySelector("button");
			const error = form.querySelector("[role=alert]");
			button.disabled = true;
			error.hidden = true;
			try {
				form.elements.answer.value = JSON.stringify(await ask(form));
				form.submit();
			} catch (err) {
				error.textContent = explain(err);
				error.hidden = false;
			} finally {
				button.disabled = false;
			}
		});
	};

	answer("[data-passkey-login]", async () => {
		const response = await fetch("/login/passkey/begin", {method: "POST"});
		if (!response.ok) {
			throw new Error(await response.text());
		}
		const publicKey = passkeys.parseRequestOptionsFromJSON(await response.json());
		return navigator.credentials.get({publicKey});
	});

	answer("[data-passkey-new]", (form) => {
		const publicKey = passkeys.parseCreationOptionsFromJSON(JSON.parse(form.dataset.passkeyNew));
		return navigator.credentials.create({publicKey});
	});
})();
