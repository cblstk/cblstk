// The live console on a server page. It shows the server's output in
// xterm.js and sends the input line as commands, over the WebSocket named
// by data-console-url. Each connection starts with the recent output, so
// the screen is cleared on every connect.
"use strict";

(() => {
	const root = document.querySelector("[data-console-url]");
	if (!root) {
		return;
	}
	const screen = root.querySelector("[data-console-screen]");
	const form = root.querySelector("[data-console-input]");
	const input = form.querySelector("input");
	const button = form.querySelector("button");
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

	const minDelay = 500;
	const maxDelay = 5000;
	let delay = minDelay;
	let socket = null;

	const setConnected = (connected, text) => {
		input.disabled = !connected;
		button.disabled = !connected;
		status.textContent = text;
	};

	const connect = () => {
		setConnected(false, "Connecting...");
		socket = new WebSocket(url);
		socket.binaryType = "arraybuffer";
		socket.addEventListener("open", () => {
			term.reset();
			setConnected(true, "Connected.");
		});
		socket.addEventListener("message", (event) => {
			if (typeof event.data === "string") {
				// A notice from the panel, not server output.
				status.textContent = event.data;
				return;
			}
			delay = minDelay;
			term.write(new Uint8Array(event.data));
		});
		socket.addEventListener("close", () => {
			setConnected(false, "Disconnected. Reconnecting...");
			setTimeout(connect, delay);
			delay = Math.min(delay * 2, maxDelay);
		});
	};

	form.addEventListener("submit", (event) => {
		event.preventDefault();
		const command = input.value.trim();
		if (command === "" || !socket || socket.readyState !== WebSocket.OPEN) {
			return;
		}
		socket.send(command);
		input.value = "";
	});

	connect();
})();
