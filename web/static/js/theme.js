// What this browser was last told about the panel: the theme, which is auto (the
// system's), light or dark, if the tree of pages is hidden, how large it and the small
// console are and on which side, if keys do something (navigation.js, which also
// changes some of these), and if the file editor has vim's (editor.js). It is loaded in the
// head without defer, so that all are set before the page is painted. Where the browser
// blocks storage, they last until the page is left.
"use strict";

const settings = (() => {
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

	const set = (name, value) => {
		root.setAttribute(`data-${name}`, value);
		save(name, value);
	};

	// A button with data-<name>-button goes to the next of values. cblstk.css
	// shows the words of the one that is set, and what follows from it.
	const choice = (name, values) => {
		const saved = load(name);
		root.setAttribute(`data-${name}`, values.includes(saved) ? saved : values[0]);
		document.addEventListener("click", (event) => {
			if (!event.target.closest(`[data-${name}-button]`)) {
				return;
			}
			set(name, values[(values.indexOf(root.getAttribute(`data-${name}`)) + 1) % values.length]);
		});
	};
	choice("theme", ["auto", "light", "dark"]);
	choice("tree", ["shown", "hidden"]);
	choice("keys", ["on", "off"]);
	choice("vim", ["off", "on"]);
	choice("tree-side", ["left", "right"]);
	choice("console-side", ["above", "below"]);

	// Sizes are in rem. The stylesheet has the ones at first, in --<name>.
	const sizes = { "tree-width": { least: 9, most: 30 }, "console-height": { least: 8, most: 48 } };
	for (const [name, { least, most }] of Object.entries(sizes)) {
		const saved = Number(load(name));
		if (saved >= least && saved <= most) {
			root.style.setProperty(`--${name}`, `${saved}rem`);
		}
	}
	const resize = (name, by) => {
		const { least, most } = sizes[name];
		const now = parseFloat(getComputedStyle(root).getPropertyValue(`--${name}`));
		const next = Math.min(Math.max(now + by, least), most);
		root.style.setProperty(`--${name}`, `${next}rem`);
		save(name, next);
	};
	const resetSizes = () => {
		for (const name of Object.keys(sizes)) {
			root.style.removeProperty(`--${name}`);
			save(name, "");
		}
	};
	return { set, resize, resetSizes };
})();
