// What this browser was last told about the look of the panel: the theme, which is
// auto (the system's), light or dark, and if the tree of pages is hidden. It is loaded in
// the head without defer, so that both are set before the page is painted. Where the
// browser blocks storage, they last until the page is left.
"use strict";

(() => {
	const root = document.documentElement;

	const load = (name) => {
		try {
			return localStorage.getItem(name);
		} catch {
			return null;
		}
	};
	const save = (name, value) => {
		try {
			localStorage.setItem(name, value);
		} catch {
			// it lasts until the page is left
		}
	};

	// Among many servers, the one that is open is in sight.
	const showCurrent = () => document.querySelector(".servers .open")?.scrollIntoView({ block: "nearest" });

	// A button with data-<name>-button goes to the next of values. cblstk.css
	// shows the words of the one that is set, and what follows from it.
	const choice = (name, values, changed) => {
		const saved = load(name);
		root.dataset[name] = values.includes(saved) ? saved : values[0];
		document.addEventListener("click", (event) => {
			if (!event.target.closest(`[data-${name}-button]`)) {
				return;
			}
			const next = values[(values.indexOf(root.dataset[name]) + 1) % values.length];
			root.dataset[name] = next;
			save(name, next);
			changed?.();
		});
	};
	choice("theme", ["auto", "light", "dark"]);
	choice("tree", ["shown", "hidden"], showCurrent);

	// The filter shows the servers whose name has what is typed.
	document.addEventListener("input", (event) => {
		if (!event.target.matches("[data-server-filter]")) {
			return;
		}
		const words = event.target.value.trim().toLowerCase();
		for (const server of document.querySelectorAll("[data-server]")) {
			server.hidden = !server.dataset.server.includes(words);
		}
	});

	document.addEventListener("DOMContentLoaded", () => {
		showCurrent();
		const navigation = document.getElementById("navigation");
		navigation?.addEventListener("toggle", showCurrent);
		// The menu of a phone that is turned on its side: the tree has its own place there.
		matchMedia("(min-width: 48rem)").addEventListener("change", (wide) => wide.matches && navigation?.hidePopover());
	});
})();
