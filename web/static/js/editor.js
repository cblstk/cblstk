// The file editor: it says while what is in it isn't saved, and the browser asks before
// the page is left with that. Where there is a mouse, Ace takes the place of the field,
// with line numbers and colours, and with vim's keys for who wants them. The field stays
// what is sent.
"use strict";

(() => {
	const form = document.querySelector("[data-editor]");
	const text = form.querySelector("textarea");
	const status = form.querySelector("[data-editor-status]");
	// The file as it came, with the line ends that a field makes of all others. What could
	// not be saved comes back as it was typed: that is no file yet.
	const contentOf = (field) => field.defaultValue.replace(/\r\n?/g, "\n");
	let saved = contentOf(text);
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
	form.addEventListener("submit", () => {
		sending = true;
	});
	addEventListener("beforeunload", (event) => {
		if (!sending && isChanged()) {
			event.preventDefault();
		}
	});

	// saveAndStay sends the form as Save does, but the page isn't left: :w. The answer is the
	// page as it would be now, with the file's new sum, or with why it wasn't saved.
	let saving = false;
	const saveAndStay = async () => {
		if (saving) {
			return;
		}
		saving = true;
		const sent = text.value;
		let now = null;
		try {
			const answer = await fetch(form.action, { method: "POST", body: new URLSearchParams([...new FormData(form), ["stay", "1"]]) });
			now = new DOMParser().parseFromString(await answer.text(), "text/html").querySelector("[data-editor]");
		} catch {
			// the panel can't be reached: there is no answer
		}
		saving = false;
		form.parentElement.querySelector(":scope > .error")?.remove();
		const why = now?.parentElement.querySelector(":scope > .error");
		if (!now || why) {
			if (why) {
				form.before(why);
			}
			status.textContent = why ? "Not saved" : "Not saved: the panel doesn't answer, or you are logged out";
			return;
		}
		saved = sent;
		delete form.dataset.unsaved;
		// If someone else has changed it since, the old sum stays: then the next save says so.
		if (contentOf(now.querySelector("textarea")) === sent) {
			form.elements.sum.value = now.elements.sum.value;
		}
		tell();
		status.textContent ||= "Saved";
	};
	const leave = (force) => {
		if (!force && isChanged()) {
			status.textContent = "Not saved yet. :w saves, :q! leaves without it";
			return;
		}
		sending = true;
		location.assign(form.dataset.folder);
	};

	// useVim gives the editor vim's keys while the buttons for them and for all keys say on.
	// Its mode is in the status line. Of the keys in the editor, those that are commands are
	// marked for navigation.js, which shows the keys pressed: "more" if one goes on.
	const useVim = (editor) => {
		const root = document.documentElement;
		const input = editor.textInput.getElement();
		const mode = Object.assign(document.createElement("span"), { className: "line-mode" });
		mode.setAttribute("role", "status");
		mode.dataset.testid = "line-mode";
		document.querySelector(".line-server")?.after(mode);
		let on = false;
		const showMode = () => {
			const says = on ? editor.keyBinding.getStatusText(editor) : "";
			const named = /^(INSERT|VISUAL)/.test(says);
			mode.textContent = !on || named ? says : `NORMAL ${says}`.trim();
			if (!on || says === "INSERT") {
				delete input.dataset.command;
			} else {
				input.dataset.command = says.replace(/^VISUAL( LINE| BLOCK)?/, "") ? "more" : "";
			}
		};
		editor.on("changeStatus", showMode);
		const turn = () => {
			const wants = root.dataset.vim === "on" && root.dataset.keys !== "off";
			if (wants === on) {
				return;
			}
			on = wants;
			editor.setKeyboardHandler(wants ? "ace/keyboard/vim" : null, () => {
				if (wants) {
					const { Vim } = ace.require("ace/keyboard/vim");
					Vim.defineEx("write", "w", saveAndStay);
					Vim.defineEx("quit", "q", (cm, { argString }) => leave(argString?.trim() === "!"));
					for (const name of ["wq", "xit"]) {
						Vim.defineEx(name, name === "wq" ? "wq" : "x", () => form.requestSubmit());
					}
					Vim.map("Y", "y$", "normal"); // as Neovim has it
				}
				showMode();
			});
		};
		new MutationObserver(turn).observe(root, { attributeFilter: ["data-vim", "data-keys"] });
		form.querySelector("[data-vim-button]").addEventListener("click", () => editor.focus());
		form.querySelector("[data-vim-bar]").hidden = false;
		turn();
	};

	// stepOf is what one step of indenting is in the file: a tab, or the fewest spaces that
	// one of its lines begins with.
	const stepOf = (content) => {
		const indents = content.match(/^(?:\t| {2,8}(?=\S))/gm) ?? [];
		return indents[0] === "\t" ? "\t" : " ".repeat(Math.min(...indents.filter((one) => one !== "\t").map((one) => one.length), 8) % 8 || 2);
	};

	// What Ace has that isn't here: these would load files of it that the panel doesn't have.
	const absent = ["showSettingsMenu", "goToNextError", "goToPreviousError", "openCommandPalette", "openCommandPallete", "modeSelect", "gotoline"];

	const start = () => {
		const box = form.querySelector("[data-code]");
		ace.config.set("basePath", "/static/vendor/ace");
		const session = ace.createEditSession(text.value, `ace/mode/${form.dataset.mode || "text"}`);
		const step = stepOf(text.value);
		session.setOptions({ useWorker: false, newLineMode: "unix", useSoftTabs: step !== "\t", tabSize: step === "\t" ? 4 : step.length });
		const { lineHeight, fontSize, fontFamily } = getComputedStyle(text);
		text.hidden = true;
		box.hidden = false;
		const editor = ace.edit(box, {
			fontFamily,
			fontSize,
			showPrintMargin: false,
			showFoldWidgets: false,
			displayIndentGuides: false,
			behavioursEnabled: false, // no second bracket that nobody typed, as in the field
			textInputAriaLabel: text.getAttribute("aria-label"),
		});
		box.style.lineHeight = lineHeight;
		editor.setTheme({ cssClass: "ace-cblstk", cssText: "", isDark: false }); // in cblstk.css, for both themes
		editor.setSession(session);
		editor.commands.removeCommands(absent);
		// Tab goes on to Save, as from any field, or a keyboard would be caught here.
		editor.commands.bindKey("Tab", null);
		editor.commands.bindKey("Shift-Tab", null);
		session.on("change", () => {
			text.value = session.getValue();
			tell();
		});
		useVim(editor);
	};

	// The browser may have put back what was typed before. On a touch screen the field is
	// better: one can choose, copy and paste in it as everywhere.
	addEventListener("pageshow", ({ persisted }) => {
		tell();
		if (!persisted && !matchMedia("(pointer: coarse)").matches) {
			start();
		}
	});
})();
