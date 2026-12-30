// What this browser was last told about the panel: the theme, which is auto (the
// system's), light or dark, if the tree of pages is hidden, and if keys do something
// (navigation.js). It is loaded in the head without defer, so that all are set before the
// page is painted. Where the browser blocks storage, they last until the page is left.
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

	// A button with data-<name>-button goes to the next of values. cblstk.css
	// shows the words of the one that is set, and what follows from it.
	const choice = (name, values) => {
		const saved = load(name);
		root.dataset[name] = values.includes(saved) ? saved : values[0];
		document.addEventListener("click", (event) => {
			if (!event.target.closest(`[data-${name}-button]`)) {
				return;
			}
			const next = values[(values.indexOf(root.dataset[name]) + 1) % values.length];
			root.dataset[name] = next;
			save(name, next);
		});
	};
	choice("theme", ["auto", "light", "dark"]);
	choice("tree", ["shown", "hidden"]);
	choice("keys", ["on", "off"]);
})();
