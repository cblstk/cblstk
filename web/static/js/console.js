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
	// variables, and its computed style resolves light-dark().
	const theme = () => {
		const style = getComputedStyle(screen);
		return {
			background: style.backgroundColor,
			foreground: style.color,
			cursor: style.outlineColor,
			selectionBackground: style.borderColor,
		};
	};

	const term = new Terminal({
		convertEol: true,
		disableStdin: true,
		fontFamily: getComputedStyle(screen).fontFamily,
		fontSize: 14,
		scrollback: 5000,
		theme: theme(),
	});
	const fit = new FitAddon.FitAddon();
	term.loadAddon(fit);
	term.open(screen);
	fit.fit();
	new ResizeObserver(() => fit.fit()).observe(screen);
	matchMedia("(prefers-color-scheme: dark)").addEventListener("change", () => {
		term.options.theme = theme();
	});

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
	let shown = null; // the output the screen shows, while it is only that

	const same = (a, b) => b !== null && a.length === b.length && a.every((x, i) => x === b[i]);

	// show puts a connection's first message on the screen: its recent
	// output, the screen's whole content.
	const show = (output) => {
		if (same(output, shown)) {
			return;
		}
		term.reset();
		term.write(output);
		shown = output;
	};

	const setConnected = (connected, text) => {
		for (const control of controls) {
			control.disabled = !connected;
		}
		status.textContent = text;
	};

	const connect = () => {
		setConnected(false, "Connecting...");
		socket = new WebSocket(url);
		socket.binaryType = "arraybuffer";
		openedAt = null;
		socket.addEventListener("open", () => {
			openedAt = Date.now();
			first = true;
			setConnected(true, "Connected.");
		});
		socket.addEventListener("message", (event) => {
			if (typeof event.data === "string") {
				// A notice from the panel, not server output.
				status.textContent = event.data;
				return;
			}
			const output = new Uint8Array(event.data);
			if (first) {
				first = false;
				show(output);
				return;
			}
			shown = null; // the screen now holds more than that output
			term.write(output);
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
		input.value = "";
	});

	connect();
})();
