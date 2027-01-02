// The file editor: it says while what is in it isn't saved, and the browser asks before
// the page is left with that. Where there is a mouse, Ace takes the place of the field,
// with line numbers and colours. The field stays what is sent.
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
	form.addEventListener("submit", () => {
		sending = true;
	});
	addEventListener("beforeunload", (event) => {
		if (!sending && isChanged()) {
			event.preventDefault();
		}
	});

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
		return editor;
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
