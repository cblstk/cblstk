// What the pages do beyond htmx's own: a question (ask.templ, or data-question) stays
// open while the block that it is in would replace itself. And a list with boxes to tick
// (contentChoices) has one for all of them, and says how many are ticked.
"use strict";

(() => {
	// The events that a block was held back from answering, for once its question is
	// closed. A poll needs none: it asks again by itself.
	const held = new Set();
	const asking = (block) => block.querySelector("details.ask[open], [data-question]") !== null;

	document.addEventListener("htmx:beforeRequest", (event) => {
		const { elt, requestConfig } = event.detail;
		if (requestConfig.verb !== "get" || !asking(elt)) {
			return;
		}
		event.preventDefault();
		if (requestConfig.triggeringEvent) {
			held.add(requestConfig.triggeringEvent.type);
		}
	});

	// toggle doesn't bubble.
	document.addEventListener("toggle", (event) => {
		if (!event.target.matches("details.ask") || asking(document)) {
			return;
		}
		for (const type of held) {
			htmx.trigger(document.body, type);
		}
		held.clear();
	}, true);

	const boxesOf = (form) => [...form.querySelectorAll("tbody input[type=checkbox]")];
	const tally = () => {
		for (const form of document.querySelectorAll("[data-choose]")) {
			const boxes = boxesOf(form);
			const ticked = boxes.filter((box) => box.checked).length;
			const all = form.querySelector("[data-choose-all]");
			all.checked = ticked === boxes.length;
			all.indeterminate = ticked > 0 && ticked < boxes.length;
			form.querySelector("[data-choose-count]").textContent = ` ${ticked} of ${boxes.length}`;
			for (const button of form.querySelectorAll("button")) {
				button.disabled = ticked === 0;
			}
		}
	};
	document.addEventListener("change", ({ target }) => {
		if (target.matches("[data-choose-all]")) {
			for (const box of boxesOf(target.form)) {
				box.checked = target.checked;
			}
		}
		if (target.closest("[data-choose]")) {
			tally();
		}
	});
	document.addEventListener("htmx:load", tally); // the list was replaced
	addEventListener("pageshow", tally); // the browser may have ticked what was ticked before
})();
