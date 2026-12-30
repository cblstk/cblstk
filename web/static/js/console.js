// The live console on a server page. It shows the server's output in
// xterm.js and sends the input line as commands, over the WebSocket named
// by data-console-url. Each connection starts with the recent output: the
// screen is redrawn with it, unless it is the output the screen already
// shows (a stopped server's console sends its output, then closes, on
// every connect). A viewer's page has no input form. A close with code
// 1008 means the session ended or access was revoked: the console then
// stops reconnecting.
"use strict";

(() => {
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

	const term = new Terminal({
		convertEol: true,
		disableStdin: true,
		fontFamily: style.fontFamily,
		fontSize: 14,
		lineHeight: 1.2,
		scrollback: 5000,
		theme: {
			background: style.backgroundColor,
			foreground: style.color,
			cursor: style.outlineColor,
			selectionBackground: style.borderColor,
		},
	});
	const fit = new FitAddon.FitAddon();
	term.loadAddon(fit);
	term.open(screen);
	fit.fit();
	new ResizeObserver(() => fit.fit()).observe(screen);

	// paint colours text with a colour of cblstk.css.
	const paint = (name) => {
		const probe = document.createElement("span");
		probe.style.color = `var(--${name})`;
		screen.append(probe);
		const [r, g, b] = getComputedStyle(probe).color.match(/\d+/g);
		probe.remove();
		return (text) => `\x1b[38;2;${r};${g};${b}m${text}\x1b[39m`;
	};
	const dim = paint("secondary");
	const good = paint("foam");
	const prompt = paint("ember");

	// highlight dims the time a line starts with, and marks that the server is up.
	// Lines with colours of their own don't match, and stay as they are.
	const highlight = (text) =>
		text.replace(/^\[\d\d:\d\d:\d\d\]/gm, dim).replace(/Done \([\d.,]+s\)! For help, type "help".*/g, good);

	const url = new URL(root.dataset.consoleUrl, location.href);
	url.protocol = url.protocol === "https:" ? "wss:" : "ws:";

	// Reconnects wait minDelay, then twice as long each time, up to
	// maxDelay. Only a connection that stayed open steadyAfter starts the
	// wait over: one the panel closes at once does not.
	const minDelay = 500;
	const maxDelay = 5000;
	const steadyAfter = 10000;
	let delay = minDelay;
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

	// say tells how the connection is. A quiet message is only for screen readers.
	const say = (text, quiet) => {
		status.textContent = text;
		status.classList.toggle("quiet", quiet);
	};

	const setConnected = (connected, text) => {
		for (const control of controls) {
			control.disabled = !connected;
		}
		say(text, connected);
	};

	const connect = () => {
		setConnected(false, "Connecting...");
		socket = new WebSocket(url);
		socket.binaryType = "arraybuffer";
		openedAt = null;
		socket.addEventListener("open", () => {
			openedAt = Date.now();
			first = true;
			decoder = new TextDecoder();
			setConnected(true, "Connected.");
		});
		socket.addEventListener("message", (event) => {
			if (typeof event.data === "string") {
				// A notice from the panel, not server output.
				say(event.data, false);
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
				setConnected(false, "Logged out or no longer allowed: reload the page.");
				return;
			}
			if (openedAt !== null && Date.now() - openedAt >= steadyAfter) {
				delay = minDelay;
			}
			setConnected(false, "Disconnected. Reconnecting...");
			setTimeout(connect, delay);
			delay = Math.min(delay * 2, maxDelay);
		});
	};

	form?.addEventListener("submit", (event) => {
		event.preventDefault();
		const input = controls[0];
		const command = input.value.trim();
		if (command === "" || !socket || socket.readyState !== WebSocket.OPEN) {
			return;
		}
		socket.send(command);
		say("Connected.", true); // a notice was about an earlier command
		shown = null;
		term.writeln(`${prompt(">")} ${command}`);
		input.value = "";
	});

	connect();
})();
