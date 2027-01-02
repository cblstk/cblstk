// What the pages do beyond htmx's own: a question (ask.templ, or data-question) stays
// open while the block that it is in would replace itself. And a list with boxes to tick
// (contentChoices) has one for all of them, and says how many are ticked. A button that
// sends something is busy until the answer is there, and a notice says when none comes.
// Times are in the browser's zone.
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

	// The page says times in UTC, as "2026-12-15 10:30 UTC" or only the day. Here they get the
	// browser's zone, to the same precision, and keep UTC in their title.
	const two = (number) => String(number).padStart(2, "0");
	const localTimes = () => {
		for (const time of document.querySelectorAll("time[datetime]:not([title])")) {
			const at = new Date(time.dateTime);
			const day = [at.getFullYear(), two(at.getMonth() + 1), two(at.getDate())].join("-");
			const clock = [at.getHours(), at.getMinutes(), at.getSeconds()].map(two).join(":");
			time.title = at.toISOString().slice(0, 19).replace("T", " ") + " UTC";
			time.textContent = `${day} ${clock}`.slice(0, time.textContent.replace(" UTC", "").length);
		}
	};
	localTimes();
	document.addEventListener("htmx:afterSwap", localTimes); // before it is drawn, which htmx:load is not

	// A busy button does nothing when it is pressed again, also by Enter in a field, which
	// presses it too. So nothing is sent twice.
	const busy = (button, is) => is ? button?.setAttribute("aria-busy", "true") : button?.removeAttribute("aria-busy");
	document.addEventListener("click", (event) => {
		if (event.target.closest?.("button[aria-busy=true]")) {
			event.preventDefault();
			event.stopImmediatePropagation();
		}
	}, true);

	// A form of the page's own leaves the page with its answer. If it doesn't, as the browser
	// was told to stop or to stay, or the page comes back out of its memory, it is over.
	document.addEventListener("submit", (event) => {
		if (!event.defaultPrevented) { // else htmx or a script sends it
			busy(event.submitter, true);
		}
	});
	const leftAlone = () => {
		for (const button of document.querySelectorAll("button[aria-busy=true]")) {
			busy(button, false);
		}
	};
	window.navigation?.addEventListener("navigateerror", leftAlone);
	addEventListener("pageshow", ({ persisted }) => persisted && leftAlone());

	// htmx says itself when a request begins and ends.
	const pressedFor = new WeakMap();
	document.addEventListener("htmx:beforeSend", ({ detail: { xhr, elt, requestConfig } }) => {
		const button = requestConfig.triggeringEvent?.submitter ?? elt.closest("button");
		if (button) {
			pressedFor.set(xhr, button);
			busy(button, true);
		}
	});
	document.addEventListener("htmx:afterRequest", ({ detail: { xhr } }) => busy(pressedFor.get(xhr), false));

	// The navigation asks for the states every few seconds. Without an answer, or with the one
	// of a proxy that has none from cblstk either, the page is out of date.
	const unreachable = document.querySelector("[data-unreachable]");
	const reached = (is) => unreachable?.toggleAttribute("hidden", is);
	for (const type of ["htmx:sendError", "htmx:timeout"]) {
		document.addEventListener(type, () => reached(false));
	}
	document.addEventListener("htmx:afterOnLoad", ({ detail: { xhr, requestConfig } }) => {
		if (![502, 503, 504].includes(xhr.status)) {
			reached(true);
		} else if (requestConfig.path.startsWith("/servers/states")) {
			reached(false); // elsewhere cblstk itself answers so, for what it can't reach
		}
	});
})();
