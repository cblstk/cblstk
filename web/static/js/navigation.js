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

	// Among many servers, the page that is open is in sight. Only the tree scrolls for that.
	const showCurrent = () => tree.querySelector("[aria-current]")?.scrollIntoView({ block: "nearest", container: "nearest" });
	showCurrent();
	tree.addEventListener("toggle", showCurrent);
	document.querySelector("[data-tree-button]").addEventListener("click", () => requestAnimationFrame(showCurrent));
	// The menu of a phone that is turned on its side: the tree has its own place there.
	matchMedia("(min-width: 48rem)").addEventListener("change", (event) => event.matches && tree.hidePopover());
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
	// isn't Latin has the name of the one that is at its place on an English keyboard, and so
	// have < and >.
	const nameOf = ({ key, code, shiftKey, ctrlKey, metaKey, altKey }) => {
		const place = /^Key([A-Z])$/.exec(code)?.[1] ?? { Comma: "<", Period: ">" }[shiftKey && code];
		if (place && !/^[\0-\x7f]|^\p{Script=Latin}/u.test(key)) {
			key = shiftKey ? place : place.toLowerCase();
		} else if (key === " " && !shiftKey) {
			key = "Space";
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

	// The windows, as Neovim has them: the tree, the page, on Overview the small console,
	// and the status line. What isn't shown is passed over.
	const page = document.getElementById("main");
	const line = document.querySelector(".line");
	const small = document.querySelector(".console.small");
	const shownOf = (list) => list.filter((one) => one?.checkVisibility());
	// Beside each other is only what isn't on a phone, and only there the windows change.
	const wide = matchMedia("(min-width: 48rem)");
	const root = document.documentElement;
	const isSet = (name, value) => wide.matches && root.getAttribute(`data-${name}`) === value;
	const columns = () => {
		const pages = isSet("alone", "console") ? [small] : [small, page];
		const both = [[tree], isSet("console-side", "below") ? pages.toReversed() : pages];
		return (isSet("tree-side", "right") ? both.toReversed() : both).map(shownOf).filter((column) => column.length);
	};
	const windowOf = (target) => [tree, line, small, page].find((one) => one?.contains(target)) ?? page;

	// The one that has the focus, and the one that had it before.
	let here = page;
	let before = page;
	const unmark = () => document.querySelector("[data-here]")?.removeAttribute("data-here");
	document.addEventListener("focusin", ({ target }) => {
		const now = windowOf(target);
		if (now !== here && !target.closest(".window")) {
			[before, here] = [here, now];
			unmark();
		}
	});
	document.addEventListener("pointerdown", unmark);

	const enter = (to) => {
		if (to !== tree && to !== line && tree.matches(":popover-open")) {
			tree.hidePopover(); // on a phone it is over the page
		}
		if (to === tree) {
			toTree();
		} else if (to === line) {
			[...line.querySelectorAll("a, button")].find((one) => one.checkVisibility()).focus();
		} else {
			to.focus({ preventScroll: to === page });
		}
		unmark();
		to.dataset.here = "";
	};
	const all = () => [...columns().flat(), line];
	const around = (from, by) => all().at((all().indexOf(from) + by) % all().length);
	const columnOf = (one) => columns().findIndex((column) => column.includes(one));
	// Of the windows beside it, the one that had the focus last, or else the first.
	const beside = (from, by) => {
		const column = from === line ? undefined : columns()[columnOf(from) + by];
		return column?.includes(before) ? before : column?.[0];
	};
	const inColumn = (from, by) => {
		const column = columns()[columnOf(from)];
		return column?.[column.indexOf(from) + by];
	};
	// What each key goes to, or undefined if there is nothing.
	const goTo = {
		h: (from) => beside(from, -1),
		l: (from) => beside(from, 1),
		j: (from) => inColumn(from, 1) ?? line,
		k: (from) => (from === line ? (shownOf([before])[0] ?? all().at(-2)) : inColumn(from, -1)),
		w: (from) => around(from, 1),
		W: (from) => around(from, -1),
		p: () => shownOf([before])[0],
		t: () => all()[0],
		b: () => line,
	};

	// One window alone, until its key is pressed again or the page is left. The tree is
	// hidden without being remembered, so that the button in the line is right.
	let treeWas = "";
	const setAlone = (one) => {
		if (one) {
			treeWas = root.dataset.tree;
			root.dataset.alone = one === tree ? "tree" : one === small ? "console" : "page";
			root.dataset.tree = one === tree ? "shown" : "hidden";
		} else {
			delete root.dataset.alone;
			root.dataset.tree = treeWas;
		}
		small?.classList.toggle("small", one !== small);
	};
	wide.addEventListener("change", () => root.dataset.alone && setAlone(null));
	// Showing or hiding the tree ends that too. This is before theme.js, which does it.
	document.querySelector("[data-tree-button]").addEventListener("click", () => {
		if (root.dataset.alone) {
			const now = root.dataset.tree;
			setAlone(null);
			root.dataset.tree = now;
		}
	});

	// The keys that change the windows, with the one that has the focus.
	const resizeTree = (by) => tree.checkVisibility() && settings.resize("tree-width", by);
	const resizeConsole = (by) => small?.checkVisibility() && settings.resize("console-height", by);
	const hideTree = (from) => {
		if (from === tree) {
			document.querySelector("[data-tree-button]").click();
			enter(shownOf([before])[0] ?? page);
		}
	};
	const change = {
		"<": () => resizeTree(-1),
		">": () => resizeTree(1),
		"-": () => resizeConsole(-2),
		"+": () => resizeConsole(2),
		"=": () => settings.resetSizes(),
		c: hideTree,
		q: hideTree,
		o: (from) => (root.dataset.alone || from !== line) && setAlone(root.dataset.alone ? null : from),
		H: () => settings.set("tree-side", "left"),
		L: () => settings.set("tree-side", "right"),
		J: () => small && settings.set("console-side", "below"),
		K: () => small && settings.set("console-side", "above"),
	};

	// "Space w" and one more key. Ctrl+W, which Neovim has for it, closes the tab in a
	// browser, but may get here where the panel is installed as an app.
	const windowKeys = ["Space w", "Ctrl+W"];
	const goByKeys = (keys, target) => {
		const start = windowKeys.find((one) => keys.startsWith(one + " "));
		const key = start && keys.slice(start.length + 1);
		if (!(key in goTo || key in change) || target.closest(".window")) {
			return false;
		}
		const from = windowOf(target);
		if (key in goTo) {
			const to = goTo[key](from);
			if (to) {
				enter(to);
			}
		} else if (wide.matches) {
			change[key](from);
		}
		return true;
	};

	const isFirst = (keys) => [...buttons().flatMap(keysOf), ...windowKeys.map((one) => one + " ")].some((one) => one.startsWith(keys + " "));

	// On a Mac, Ctrl+K deletes the rest of a line in a field.
	const notHere = /^(Mac|iP)/.test(navigator.platform) ? "Ctrl+K" : "Cmd+K";
	let first = { key: "", at: 0 }; // of two keys, or two of three, forgotten after a second
	// Before anything on the page gets it: the console keeps what is typed there to itself.
	document.addEventListener("keydown", (event) => {
		const { target, timeStamp } = event;
		// Shift alone is no key: it is held for the one that comes.
		const held = ["Shift", "Control", "Alt", "AltGraph", "Meta"].includes(event.key);
		if (keysAreOff() || event.isComposing || held || target === filter) {
			return;
		}
		const key = nameOf(event);
		const typing = target.closest("input, select, textarea") !== null;
		if (key === notHere || (typing && !/^(Ctrl|Cmd)\+/.test(key))) {
			return;
		}
		if (key === "Space" && target.closest("button, summary")) {
			return; // it presses that
		}
		const { key: before, at } = first;
		first = { key: "", at: 0 };
		const both = before && timeStamp - at < 1000 ? `${before} ${key}` : "";
		if (both && (press(both) || goByKeys(both, target))) {
			event.preventDefault();
			if (both === "Space e" && tree.checkVisibility()) {
				toTree();
			}
			return;
		}
		const begins = (keys) => {
			if (typing || !isFirst(keys)) {
				return false;
			}
			first = { key: keys, at: timeStamp };
			return true;
		};
		if (begins(both) || press(key) || (tree.contains(target) && walk(key, target)) || begins(key)) {
			event.preventDefault(); // Space would scroll the page, too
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
