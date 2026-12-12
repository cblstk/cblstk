// Draws the two-factor set-up QR code on the account page: the otpauth link
// in data-otpauth, encoded with qrcode-generator and drawn as SVG with DOM
// calls (never as markup), dark on light in either theme so that phone
// cameras read it. The colours come from cblstk.css.
"use strict";

(() => {
	const box = document.querySelector("[data-otpauth]");
	if (!box || typeof qrcode !== "function") {
		return;
	}
	const qr = qrcode(0, "M");
	qr.addData(box.dataset.otpauth);
	qr.make();

	const modules = qr.getModuleCount();
	const quiet = 4; // the margin scanners need, in modules
	const size = modules + 2 * quiet;
	const svgNS = "http://www.w3.org/2000/svg";
	const svg = document.createElementNS(svgNS, "svg");
	svg.setAttribute("viewBox", `0 0 ${size} ${size}`);
	svg.setAttribute("role", "img");
	svg.setAttribute("aria-label", "QR code of the set-up key below");
	svg.setAttribute("shape-rendering", "crispEdges");

	const light = document.createElementNS(svgNS, "rect");
	light.setAttribute("class", "totp-qr-light");
	light.setAttribute("width", String(size));
	light.setAttribute("height", String(size));

	const steps = [];
	for (let row = 0; row < modules; row++) {
		for (let col = 0; col < modules; col++) {
			if (qr.isDark(row, col)) {
				steps.push(`M${col + quiet} ${row + quiet}h1v1h-1z`);
			}
		}
	}
	const dark = document.createElementNS(svgNS, "path");
	dark.setAttribute("class", "totp-qr-dark");
	dark.setAttribute("d", steps.join(""));

	svg.append(light, dark);
	box.replaceChildren(svg);
})();
