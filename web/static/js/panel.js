// What the pages do beyond htmx's own: a question (ask.templ, or data-question) stays
// open while the block that it is in would replace itself.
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
})();
