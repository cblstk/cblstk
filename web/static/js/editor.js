// The file editor: it says while what is in it isn't saved, and the browser asks before
// the page is left with that.
"use strict";

(() => {
	const form = document.querySelector("[data-editor]");
	const text = form.querySelector("textarea");
	const status = form.querySelector("[data-editor-status]");
	// The file as it came, with the line ends that a field makes of all others. What could
	// not be saved comes back as it was typed: that is no file yet.
	const saved = text.defaultValue.replace(/\r\n?/g, "\n");
	const isChanged = () => "unsaved" in form.dataset || text.value !== saved;
	let sending = false;
	const tell = () => {
		sending = false;
		const says = isChanged() ? "Not saved yet" : "";
		if (status.textContent !== says) {
			status.textContent = says; // once, or a screen reader says it at every key
		}
	};
	text.addEventListener("input", tell);
	addEventListener("pageshow", tell); // the browser may have put back what was typed before
	form.addEventListener("submit", () => {
		sending = true;
	});
	addEventListener("beforeunload", (event) => {
		if (!sending && isChanged()) {
			event.preventDefault();
		}
	});
})();
