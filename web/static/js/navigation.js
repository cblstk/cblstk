// The tree of pages and the server list (navigation.templ, picker.templ): what they do
// beyond opening and closing, which needs no script.
"use strict";

(() => {
	const tree = document.getElementById("navigation");
	const picker = document.getElementById("picker");
	if (!tree || !picker) {
		return; // nobody is logged in
	}

	// Among many servers, the page that is open is in sight.
	const showCurrent = () => tree.querySelector("[aria-current]")?.scrollIntoView({ block: "nearest" });
	showCurrent();
	tree.addEventListener("toggle", showCurrent);
	document.querySelector("[data-tree-button]").addEventListener("click", () => requestAnimationFrame(showCurrent));
	// The menu of a phone that is turned on its side: the tree has its own place there.
	matchMedia("(min-width: 48rem)").addEventListener("change", (wide) => wide.matches && tree.hidePopover());

	const filter = picker.querySelector("[data-server-filter]");
	if (!filter) {
		return; // no servers
	}
	const rows = [...picker.querySelectorAll("[data-server]")].map((row) => ({ row, link: row.querySelector("a"), name: row.dataset.server.toLowerCase() }));
	const open = rows.find(({ link }) => link.classList.contains("picked")) ?? rows[0];
	let picked = open;

	// The filter keeps the focus while the arrows move through the rows. So a screen
	// reader is told that they are its options, and which one is picked.
	document.getElementById("picker-list").setAttribute("role", "listbox");
	for (const { row, link } of rows) {
		row.setAttribute("role", "none");
		link.setAttribute("role", "option");
	}
	const pick = (next) => {
		picked = next;
		for (const { link } of rows) {
			link.classList.toggle("picked", link === picked?.link);
			link.setAttribute("aria-selected", link === picked?.link);
		}
		filter.setAttribute("aria-activedescendant", picked?.link.id ?? "");
		picked?.row.scrollIntoView({ block: "nearest" });
	};

	const shown = () => rows.filter(({ row }) => !row.hidden);
	const narrow = () => {
		const words = filter.value.trim().toLowerCase();
		for (const { row, name } of rows) {
			row.hidden = !name.includes(words);
		}
		const left = shown();
		picker.querySelector("[data-picker-count]").textContent = `${left.length}/${rows.length}`;
		picker.querySelector("[data-picker-none]").textContent = left.length ? "" : "No server has that in its name.";
		pick(words ? left[0] : open);
	};
	const move = (by) => {
		const left = shown();
		if (left.length) {
			pick(left[(left.indexOf(picked) + by + left.length) % left.length]);
		}
	};

	filter.addEventListener("input", narrow);
	filter.addEventListener("keydown", (event) => {
		if (event.isComposing) {
			return;
		}
		const act = { ArrowDown: () => move(1), ArrowUp: () => move(-1), Enter: () => picked?.link.click() }[event.key];
		if (act) {
			event.preventDefault();
			act();
		}
	});
	picker.addEventListener("toggle", (event) => {
		if (event.newState !== "open") {
			return;
		}
		filter.value = "";
		narrow();
		// On a touch screen that would bring up the keyboard, over the list.
		if (!matchMedia("(pointer: coarse)").matches) {
			filter.focus();
		}
	});
})();
