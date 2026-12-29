// The theme: auto (the system's), light or dark, as this browser was last
// told. It is loaded in the head without defer, so that it is set before the page
// is painted. Where the browser blocks storage, it lasts until the page is left.
"use strict";

(() => {
	const themes = ["auto", "light", "dark"];
	const root = document.documentElement;

	const load = () => {
		try {
			return localStorage.getItem("theme");
		} catch {
			return null;
		}
	};
	const save = (theme) => {
		try {
			localStorage.setItem("theme", theme);
		} catch {
			// it lasts until the page is left
		}
	};

	const saved = load();
	root.dataset.theme = themes.includes(saved) ? saved : themes[0];

	// cblstk.css shows the words of the theme that is set.
	document.addEventListener("click", (event) => {
		if (!event.target.closest("[data-theme-button]")) {
			return;
		}
		const next = themes[(themes.indexOf(root.dataset.theme) + 1) % themes.length];
		root.dataset.theme = next;
		save(next);
	});
})();
