// The tree of pages and the server list (navigation.templ, picker.templ): what they do
// beyond opening and closing, which needs no script. And the keys, which press what is
// on the page.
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
	// Over an open Menu the list of keys doesn't give the focus back by itself.
	const shortcuts = document.getElementById("shortcuts");
	shortcuts.addEventListener("toggle", (event) => {
		const lost = document.activeElement === document.body || shortcuts.contains(document.activeElement);
		if (event.newState === "closed" && tree.matches(":popover-open") && lost) {
			tree.querySelector("[popovertarget=shortcuts]").focus();
		}
	});

	const filter = picker.querySelector("[data-server-filter]");

	const keysAreOff = () => document.documentElement.dataset.keys === "off";
	// nameOf is the name of the key that event is about: "f", "Space", "Ctrl+K". A letter that
	// isn't Latin has the name of the one that is at its place on an English keyboard.
	const nameOf = ({ key, code, shiftKey, ctrlKey, metaKey, altKey }) => {
		if (!shiftKey) {
			const place = /^Key([A-Z])$/.exec(code);
			if (place && !/^[\0-\x7f]|^\p{Script=Latin}/u.test(key)) {
				key = place[1].toLowerCase();
			} else if (key === " ") {
				key = "Space";
			}
		}
		const held = [ctrlKey && "Ctrl+", metaKey && "Cmd+", altKey && "Alt+"].filter(Boolean).join("");
		return held ? held + key.toUpperCase() : key;
	};

	// The keys of the page are those in the data-press of its buttons and links, such as
	// "Space f, Ctrl+K". So there are none for what this user or this page doesn't have.
	const keysOf = (button) => button.dataset.press.split(", ");
	const buttons = () => [...document.querySelectorAll("[data-press]")];
	const press = (keys) => {
		const all = buttons().filter((button) => keysOf(button).includes(keys));
		const button = all.find((one) => one.checkVisibility()) ?? all[0];
		button?.click();
		return button !== undefined;
	};
	// In the tree, j and k go to the row below and above, h folds a folder and l unfolds it.
	// A server is one row: its arrow, which only the Tab key gets to, counts as its name.
	const treeRows = () => [...tree.querySelectorAll("a, button, summary:not(.servers *)")].filter((row) => row.checkVisibility());
	const folderOf = (row) => (row.matches(".server") ? row.nextElementSibling : row.closest("details"));
	const nameOfFolder = (folder) => folder.parentElement.querySelector(":scope > .server") ?? folder.firstElementChild;
	const walk = (key, target) => {
		const folder = folderOf(target);
		const all = treeRows();
		const at = all.indexOf(target.matches(".servers summary") ? nameOfFolder(folder) : target);
		const fold = () => {
			if (folder?.open) {
				folder.open = false;
				nameOfFolder(folder).focus();
			}
		};
		const act = { j: () => all[at + 1]?.focus(), k: () => all[at - 1]?.focus(), h: fold, l: () => folder?.setAttribute("open", "") }[key];
		act?.();
		return act !== undefined;
	};
	const toTree = () => {
		const all = treeRows();
		(all.find((row) => row.hasAttribute("aria-current")) ?? all[0]).focus();
	};

	const isFirst = (key) => buttons().some((button) => keysOf(button).some((keys) => keys.startsWith(key + " ")));

	// On a Mac, Ctrl+K deletes the rest of a line in a field.
	const notHere = /^(Mac|iP)/.test(navigator.platform) ? "Ctrl+K" : "Cmd+K";
	let first = { key: "", at: 0 }; // of two keys, forgotten after a second
	// Before anything on the page gets it: the console keeps what is typed there to itself.
	document.addEventListener("keydown", (event) => {
		const { target, timeStamp } = event;
		if (keysAreOff() || event.isComposing || target === filter) {
			return;
		}
		const key = nameOf(event);
		if (key === notHere || (target.closest("input, select, textarea") && !/^(Ctrl|Cmd)\+/.test(key))) {
			return;
		}
		if (key === "Space" && target.closest("button, summary")) {
			return; // it presses that
		}
		const { key: before, at } = first;
		first = { key: "", at: 0 };
		const both = before && timeStamp - at < 1000 ? `${before} ${key}` : "";
		if (both && press(both)) {
			event.preventDefault();
			if (both === "Space e" && tree.checkVisibility()) {
				toTree();
			}
		} else if (press(key) || (tree.contains(target) && walk(key, target))) {
			event.preventDefault();
		} else if (isFirst(key)) {
			first = { key, at: timeStamp };
			event.preventDefault(); // or Space would scroll the page
		}
	}, true);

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
		const down = () => move(1);
		const up = () => move(-1);
		const keys = keysAreOff() ? {} : { "Ctrl+J": down, "Ctrl+K": up };
		const act = { ArrowDown: down, ArrowUp: up, Enter: () => picked?.link.click(), ...keys }[nameOf(event)];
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
