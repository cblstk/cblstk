// The live console on a server page. It shows the server's output in
// xterm.js and sends the input line as commands, over the WebSocket named
// by data-console-url. Arrow up and down go through the commands sent since
// the page was loaded; nothing is stored. Each connection starts with the recent output: the
// screen is redrawn with it, unless it is the output the screen already
// shows (a stopped server's console sends its output, then closes, on
// every connect). A viewer's page has no input form. A close with code
// 1008 means the session ended or access was revoked: the console then
// stops reconnecting.
"use strict";

(async () => {
	const root = document.querySelector("[data-console-url]");
	if (!root) {
		return;
	}
	const screen = root.querySelector("[data-console-screen]");
	const form = root.querySelector("[data-console-input]"); // absent for viewers
	const controls = form ? [form.querySelector("input"), form.querySelector("button")] : [];
	const status = root.querySelector("[data-console-status]");

	// Colours come from cblstk.css: the screen element is styled with the
	// variables, which its computed style resolves. They are the same in both themes.
	const style = getComputedStyle(screen);
	const probe = document.createElement("span");
	screen.append(probe);
	const colour = (name) => {
		probe.style.color = `var(--${name})`;
		return getComputedStyle(probe).color;
	};

	// The sixteen colours that a server can write in. There are fewer in the brand, so
	// green and blue are both foam. Bright ones are the same, but for grey and white.
	const ansi = { black: "overlay", red: "love", green: "foam", yellow: "gold", blue: "foam", magenta: "iris", cyan: "ember", white: "secondary" };
	const bright = { ...ansi, black: "secondary", white: "text" };
	const sixteen = {};
	for (const [name, token] of Object.entries(ansi)) {
		sixteen[name] = colour(token);
		sixteen["bright" + name[0].toUpperCase() + name.slice(1)] = colour(bright[name]);
	}

	// paint returns what writes a text in a colour of cblstk.css.
	const paint = (name) => {
		const [r, g, b] = colour(name).match(/\d+/g);
		return (text) => `\x1b[38;2;${r};${g};${b}m${text}\x1b[39m`;
	};
	const dim = paint("secondary");
	const good = paint("foam");
	const prompt = paint("ember");
	probe.remove();

	// xterm.js measures its letters once, so the font has to be there first. Without it
	// the console works too, in the computer's own.
	const size = 14;
	await Promise.allSettled(["400", "700"].map((weight) => document.fonts.load(`${weight} ${size}px ${style.fontFamily}`)));

	const term = new Terminal({
		convertEol: true,
		disableStdin: true,
		fontFamily: style.fontFamily,
		fontSize: size,
		lineHeight: 1.2,
		minimumContrastRatio: 4.5, // for the colours that a server picks itself
		scrollback: 5000,
		theme: {
			background: style.backgroundColor,
			foreground: style.color,
			cursor: style.outlineColor,
			selectionBackground: style.borderColor,
			...sixteen,
		},
	});
	// It takes no typing, so Tab goes on from it, as from anything else on the page.
	term.attachCustomKeyEventHandler(({ key }) => key !== "Tab");
	// What navigation.js scrolls it by: a line, half of what is shown, or all there is.
	root.addEventListener("console-scroll", ({ detail: { unit, by } }) => {
		term.scrollLines(by * { line: 1, half: Math.ceil(term.rows / 2), end: term.buffer.active.length }[unit]);
	});
	const fit = new FitAddon.FitAddon();
	term.loadAddon(fit);
	term.open(screen);
	fit.fit();
	new ResizeObserver(() => fit.fit()).observe(screen);

	// highlight dims the time a line starts with, and marks that the server is up.
	// Lines with colours of their own don't match, and stay as they are. The times are
	// "[12:00:01]", Paper's "[12:00:01 INFO]" and Forge's "[30Dec2026 12:00:01.234]".
	const highlight = (text) =>
		text.replace(/^\[(\d\d\w{3}\d{4} )?\d\d:\d\d:\d\d(\.\d+)?( INFO)?\]/gm, (time) => dim(time)).replace(/Done \([\d.,]+s\)! For help, type "help".*/g, (done) => good(done));

	const url = new URL(root.dataset.consoleUrl, location.href);
	url.protocol = url.protocol === "https:" ? "wss:" : "ws:";

	// Reconnects wait minDelay, then twice as long each time, up to
	// maxDelay. Only a connection that stayed open steadyAfter starts the
	// wait over: one the panel closes at once does not.
	const minDelay = 500;
	const maxDelay = 5000;
	const steadyAfter = 10000;
	let delay = minDelay;
	let retry = 0; // the timer of the next connection
	let socket = null;
	let openedAt = null; // when the current connection opened
	let first = false; // the next message is the connection's first
	let decoder = null; // of the current connection: a letter may be split over two messages
	let shown = null; // the output the screen shows, while it is only that

	const same = (a, b) => b !== null && a.length === b.length && a.every((x, i) => x === b[i]);

	// show puts a connection's first message on the screen: its recent
	// output, the screen's whole content.
	const show = (output, text) => {
		if (same(output, shown)) {
			return;
		}
		term.reset();
		term.write(highlight(text));
		shown = output;
	};

	// say tells how the console is. A quiet message is only for screen readers.
	const say = (text, quiet = false) => {
		status.textContent = text;
		status.classList.toggle("quiet", quiet);
	};

	// The state block on the bar knows if the server has a process.
	const active = () => root.querySelector("[data-active]").dataset.active === "true";

	// update shows how the console is, if that has changed: a notice stays until then.
	let link = "Connecting..."; // how the connection is while it isn't open
	let refused = false;
	let told = "";
	const update = () => {
		const ready = socket.readyState === WebSocket.OPEN && active();
		for (const control of controls) {
			control.disabled = !ready;
		}
		let now = link;
		if (refused) {
			now = "Logged out or no longer allowed: reload the page.";
		} else if (!active()) {
			now = "Not running.";
		} else if (ready) {
			now = "Connected.";
		}
		if (now !== told) {
			told = now;
			say(now, ready);
		}
	};

	const connect = () => {
		clearTimeout(retry);
		socket = new WebSocket(url);
		socket.binaryType = "arraybuffer";
		openedAt = null;
		update();
		socket.addEventListener("open", () => {
			openedAt = Date.now();
			first = true;
			decoder = new TextDecoder();
			update();
		});
		socket.addEventListener("message", (event) => {
			if (typeof event.data === "string") {
				// A notice from the panel, not server output.
				say(event.data);
				return;
			}
			const output = new Uint8Array(event.data);
			const text = decoder.decode(output, { stream: true });
			if (first) {
				first = false;
				show(output, text);
				return;
			}
			shown = null; // the screen now holds more than that output
			term.write(highlight(text));
		});
		socket.addEventListener("close", (event) => {
			if (event.code === 1008) {
				refused = true;
				update();
				return;
			}
			if (openedAt !== null && Date.now() - openedAt >= steadyAfter) {
				delay = minDelay;
			}
			link = "Disconnected. Reconnecting...";
			update();
			retry = setTimeout(connect, delay);
			delay = Math.min(delay * 2, maxDelay);
		});
	};

	// The state block replaces itself every 2 s: once the server has a process again,
	// its console is there without waiting for the next try.
	root.addEventListener("htmx:load", () => {
		if (active() && !refused && socket.readyState === WebSocket.CLOSED) {
			delay = minDelay;
			connect();
			return;
		}
		update();
	});

	// The commands sent since the page was loaded. at is the one in the input line, and
	// after the last comes what was typed before looking at them.
	const sent = [];
	let at = 0;
	let draft = "";
	controls[0]?.addEventListener("keydown", (event) => {
		const step = { ArrowUp: -1, ArrowDown: 1 }[event.key];
		if (!step || event.isComposing) {
			return;
		}
		event.preventDefault(); // it would move the cursor to the line's other end
		const to = at + step;
		if (to < 0 || to > sent.length) {
			return;
		}
		if (at === sent.length) {
			draft = event.target.value;
		}
		at = to;
		event.target.value = at === sent.length ? draft : sent[at];
	});

	form?.addEventListener("submit", (event) => {
		event.preventDefault();
		const input = controls[0];
		const command = input.value.trim();
		if (command === "" || socket.readyState !== WebSocket.OPEN) {
			return;
		}
		socket.send(command);
		say("Connected.", true); // a notice was about an earlier command
		shown = null;
		term.writeln(`${prompt(">")} ${command}`);
		input.value = "";
		if (command !== sent.at(-1)) {
			sent.push(command);
		}
		at = sent.length;
	});

	connect();
})();
