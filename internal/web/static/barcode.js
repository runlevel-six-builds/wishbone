// The barcode scanner on the add-item form. Loaded only there, and only when
// barcode lookup is switched on.
//
// Every frame is decoded on this device, by the vendored zxing-wasm reader, and
// thrown away. What a scan produces is a number in the box somebody could have
// typed it into, submitted through the same form.
//
// The rule that shapes this file: the camera must never stay on. Everything a
// scan holds hangs off one object, stop() is the only way out, and every step
// that waited for something checks it still belongs to the current scan before
// going on. That is what handles a Cancel during the permission prompt, when
// the camera arrives after nobody wants it any more.
(function () {
	"use strict";

	var card = document.getElementById("barcode-card");
	if (!card) { return; }
	var dialog = document.getElementById("barcode-dialog");
	var video = dialog.querySelector("video");
	var form = card.querySelector("form");
	var digits = form.querySelector("[name=barcode]");
	var format = form.querySelector("[name=format]");
	var message = card.querySelector("[data-barcode-message]");
	var status = dialog.querySelector("[data-barcode-status]");

	var FORMATS = ["EAN13", "EAN8", "UPCA", "UPCE"];
	var FRAME_EDGE = 1280;
	var FRAME_PAUSE = 100;

	var current = null; // the scan in progress
	var decoder = null; // a promise for the reader, once one has been asked for

	function say(text) { message.textContent = text; }

	// Loads the decoder script, then its wasm, from this server. locateFile has
	// to be overridden before anything is read: left alone, the library fetches
	// its wasm from a public CDN.
	function loadDecoder() {
		if (decoder) { return decoder; }
		decoder = new Promise(function (resolve, reject) {
			if (window.ZXingWASM) { resolve(); return; }
			var script = document.createElement("script");
			script.src = card.getAttribute("data-decoder");
			script.onload = resolve;
			script.onerror = function () {
				script.remove();
				reject(new Error("decoder script did not load"));
			};
			document.head.appendChild(script);
		}).then(function () {
			return window.ZXingWASM.prepareZXingModule({
				overrides: {
					locateFile: function () { return card.getAttribute("data-decoder-wasm"); }
				},
				fireImmediately: true
			});
		}).catch(function (err) {
			// Forget the failure, so the next scan tries again.
			decoder = null;
			if (window.ZXingWASM) { window.ZXingWASM.purgeZXingModule(); }
			err = new Error(String(err));
			err.name = "DecoderError";
			throw err;
		});
		return decoder;
	}

	function release(stream) {
		stream.getTracks().forEach(function (track) { track.stop(); });
	}

	// stop ends the current scan, whatever state it is in. Safe to call twice.
	function stop() {
		var scan = current;
		current = null;
		if (scan) {
			clearTimeout(scan.timer);
			if (scan.stream) { release(scan.stream); }
			video.srcObject = null;
		}
		if (dialog.open) { dialog.close(); }
	}

	function fail(err) {
		stop();
		say(explain(err));
		digits.focus();
	}

	function explain(err) {
		switch (err && err.name) {
		case "NotAllowedError":
		case "SecurityError":
			return "The camera is not allowed here. Allow it in your browser's settings, or type the digits instead.";
		case "NotFoundError":
		case "OverconstrainedError":
			return "No camera was found. Type the digits instead.";
		case "NotReadableError":
		case "AbortError":
			return "The camera could not be started; another app may be using it. Try again, or type the digits instead.";
		case "DecoderError":
			return "The barcode reader could not be loaded. Check your connection and try again, or type the digits instead.";
		default:
			return "Scanning stopped working. Try again, or type the digits instead.";
		}
	}

	function start() {
		if (current) { return; }
		say("");
		if (!window.isSecureContext) {
			say("The camera only works when Wishbone is opened over https. Type the digits instead.");
			digits.focus();
			return;
		}
		if (!navigator.mediaDevices || !navigator.mediaDevices.getUserMedia ||
			typeof dialog.showModal !== "function") {
			say("This browser cannot use the camera here. Type the digits instead.");
			digits.focus();
			return;
		}

		var scan = current = { stream: null, timer: 0, last: "", canvas: document.createElement("canvas") };
		status.textContent = "Waiting for the camera…";
		dialog.showModal();

		navigator.mediaDevices.getUserMedia({
			audio: false,
			video: { facingMode: "environment", width: { ideal: 1280 }, height: { ideal: 720 } }
		}).then(function (stream) {
			if (current !== scan) { release(stream); return; }
			scan.stream = stream;
			// The camera can also go away by itself: unplugged, or permission
			// withdrawn. stop() on a track does not fire this.
			stream.getTracks().forEach(function (track) {
				track.addEventListener("ended", function () {
					if (current === scan) { fail(null); }
				});
			});
			status.textContent = "Getting the barcode reader ready…";
			video.muted = true;
			video.srcObject = stream;
			return Promise.all([loadDecoder(), video.play()]).then(function () {
				if (current !== scan) { return; }
				status.textContent = "Hold it steady, with the whole barcode in the picture.";
				look(scan);
			});
		}).catch(function (err) {
			if (current === scan) { fail(err); }
		});
	}

	// look reads one frame, then arranges for the next.
	function look(scan) {
		// Not only the promise below can fail: drawing can throw, and from a
		// timer nobody else would catch it and turn the camera off.
		try { read(scan); } catch (err) { fail(err); }
	}

	function read(scan) {
		var w = video.videoWidth, h = video.videoHeight;
		var again = function () {
			if (current === scan) { scan.timer = setTimeout(function () { look(scan); }, FRAME_PAUSE); }
		};
		if (!w || !h) { again(); return; }

		var scale = Math.min(1, FRAME_EDGE / Math.max(w, h));
		scan.canvas.width = Math.round(w * scale);
		scan.canvas.height = Math.round(h * scale);
		var ctx = scan.canvas.getContext("2d", { willReadFrequently: true });
		ctx.drawImage(video, 0, 0, scan.canvas.width, scan.canvas.height);
		var frame = ctx.getImageData(0, 0, scan.canvas.width, scan.canvas.height);

		window.ZXingWASM.readBarcodes(frame, { formats: FORMATS, maxNumberOfSymbols: 1 }).then(function (results) {
			if (current !== scan) { return; }
			var got = results.length ? printed(results[0]) : null;
			// Two frames have to agree. One check digit lets a tenth of misreads
			// through, and a wrong number here is a wrong product.
			var key = got ? got.format + got.digits : "";
			if (got && key === scan.last) {
				stop();
				digits.value = got.digits;
				format.value = got.format;
				submit();
				return;
			}
			if (got) { scan.last = key; }
			again();
		}).catch(function (err) {
			if (current === scan) { fail(err); }
		});
	}

	// printed turns a result back into the number on the package. The reader
	// reports a UPC-A as an EAN-13 with a zero in front, and a UPC-E already
	// expanded, with the eight printed digits beside it.
	function printed(result) {
		if (!result.isValid) { return null; }
		var text = result.text;
		switch (result.format) {
		case "EAN13":
		case "UPCA":
			if (text.length === 13 && text.charAt(0) === "0") { text = text.slice(1); }
			return { format: text.length === 12 ? "upca" : "ean13", digits: text };
		case "EAN8":
			return { format: "ean8", digits: text };
		case "UPCE":
			return { format: "upce", digits: JSON.parse(result.extra).UPCE };
		}
		return null;
	}

	function submit() {
		if (form.requestSubmit) { form.requestSubmit(); } else { window.htmx.trigger(form, "submit"); }
	}

	card.querySelector("[data-barcode-scan]").addEventListener("click", start);
	dialog.querySelector("[data-barcode-cancel]").addEventListener("click", stop);
	// Escape, and anything else that closes the dialog. The event arrives a
	// moment after the closing, so a scan started since then is left alone.
	dialog.addEventListener("close", function () { if (!dialog.open) { stop(); } });
	window.addEventListener("pagehide", stop);
	document.addEventListener("visibilitychange", function () { if (document.hidden) { stop(); } });

	// Once somebody edits the number, what the scanner said about it is stale.
	digits.addEventListener("input", function () { format.value = ""; });

	// The server words its own failures. These are for when it was not reached.
	form.addEventListener("htmx:beforeRequest", function () { say(""); });
	["htmx:sendError", "htmx:timeout", "htmx:responseError"].forEach(function (name) {
		form.addEventListener(name, function () {
			say("The lookup did not go through. Check your connection and try again, or fill in the form below by hand.");
		});
	});
})();
