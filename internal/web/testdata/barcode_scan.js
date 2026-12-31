// Runs static/barcode.js in a stand-in page: just enough DOM, a pretend camera
// whose tracks record being stopped, and the real vendored decoder reading
// barcodes drawn here. Run by TestScannerScript; exits non-zero on failure.
"use strict";
const assert = require("assert");
const fs = require("fs");
const path = require("path");
const vm = require("vm");

const dir = path.join(__dirname, "..", "static");
const source = (name) => fs.readFileSync(path.join(dir, name));

class Element {
  constructor(attrs = {}, children = {}) {
    Object.assign(this, { attrs, children, listeners: {}, value: "", textContent: "" });
  }
  getAttribute(name) { return this.attrs[name]; }
  querySelector(sel) { assert(this.children[sel], "unexpected selector " + sel); return this.children[sel]; }
  addEventListener(name, fn) { (this.listeners[name] ||= []).push(fn); }
  fire(name) { (this.listeners[name] || []).forEach((fn) => fn({})); }
  focus() {}
}

const L = "0001101 0011001 0010011 0111101 0100011 0110001 0101111 0111011 0110111 0001011".split(" ");
const flip = (s) => s.replace(/./g, (c) => 1 - c);
const R = L.map(flip);
const G = R.map((s) => [...s].reverse().join(""));
const draw = (digits, table) => [...digits].map((d) => table[d]).join("");
const drawn = {
  // Number system 0 puts UPC-A's first digit in the bars like any other.
  "036000291452": "101" + draw("036000", L) + "01010" + draw("291452", R) + "101",
  "96385074": "101" + draw("9638", L) + "01010" + draw("5074", R) + "101",
  // 0 425261 4: check digit 4 means the parity pattern G L G G L L.
  "04252614": "101" + G[4] + L[2] + G[5] + G[2] + L[6] + L[1] + "010101",
  // Leading 4: parity L G L L G G for the first group.
  "4006381333931": "101" + L[0] + G[0] + L[6] + L[3] + G[8] + G[1] + "01010" + draw("333931", R) + "101",
};
function frame(digits) {
  const w = 640, h = 240, data = new Uint8ClampedArray(w * h * 4).fill(255);
  [...(drawn[digits] || "")].forEach((bit, i) => {
    if (bit === "0") return;
    for (let y = 40; y < 200; y++) for (let x = 60 + i * 4; x < 64 + i * 4; x++) data.fill(0, (y * w + x) * 4, (y * w + x) * 4 + 3);
  });
  return { data, width: w, height: h };
}

// page builds a fresh page. show is the barcode in front of the camera.
function page({ show = "", secure = true, camera = true, getUserMedia, scriptFails = false, drawFails = false } = {}) {
  const p = { tracks: [], submitted: [], loaded: [], fetched: [], drawn: 0 };
  p.digits = new Element();
  p.format = new Element();
  p.message = new Element();
  p.scan = new Element();
  p.cancel = new Element();
  p.video = Object.assign(new Element(), { videoWidth: 640, videoHeight: 240, play: async () => {} });
  p.form = new Element({}, { "[name=barcode]": p.digits, "[name=format]": p.format });
  p.form.requestSubmit = () => p.submitted.push([p.format.value, p.digits.value]);
  p.dialog = new Element({}, { video: p.video, "[data-barcode-status]": new Element(), "[data-barcode-cancel]": p.cancel });
  p.dialog.open = false;
  p.dialog.showModal = () => { p.dialog.open = true; };
  p.dialog.close = () => { p.dialog.open = false; setTimeout(() => p.dialog.fire("close"), 0); };
  const card = new Element(
    { "data-decoder": "/static/zxing_reader.js?v=1", "data-decoder-wasm": "/static/zxing_reader.wasm?v=1" },
    { form: p.form, "[data-barcode-message]": p.message, "[data-barcode-scan]": p.scan });

  p.stream = () => {
    const track = Object.assign(new Element(), { stopped: false, stop() { this.stopped = true; } });
    p.tracks.push(track);
    return { getTracks: () => [track] };
  };
  const document = Object.assign(new Element(), {
    hidden: false,
    getElementById: (id) => ({ "barcode-card": card, "barcode-dialog": p.dialog })[id],
    createElement: (tag) => tag === "canvas"
      ? { getContext: () => ({
          // From the second frame on, which is read from a timer.
          drawImage() { if (drawFails && p.drawn++) throw new Error("no picture"); },
          getImageData: () => frame(show),
        }) }
      : Object.assign(new Element(), { remove() {} }),
    head: {
      appendChild(script) {
        p.loaded.push(script.src);
        setTimeout(() => {
          if (scriptFails) return script.onerror();
          vm.runInContext(String(source("zxing_reader.js")), window);
          script.onload();
        }, 0);
      },
    },
  });
  const window = Object.assign(new Element(), {
    document, console, setTimeout, clearTimeout, URL, TextDecoder, WebAssembly, Response,
    isSecureContext: secure,
    ImageData: class {},
    navigator: {
      mediaDevices: camera ? {
        getUserMedia: (want) => { p.asked = want; return getUserMedia ? getUserMedia(p) : Promise.resolve(p.stream()); },
      } : undefined,
    },
    fetch: async (url) => {
      p.fetched.push(String(url));
      return new Response(source("zxing_reader.wasm"), { headers: { "Content-Type": "application/wasm" } });
    },
  });
  window.window = window;
  p.window = window;
  p.document = document;
  vm.createContext(window);
  vm.runInContext(String(source("barcode.js")), window);
  p.scanning = () => until(() => p.dialog.children["[data-barcode-status]"].textContent.startsWith("Hold it"));
  return p;
}

const wait = (ms) => new Promise((r) => setTimeout(r, ms));
async function until(ok) {
  for (let i = 0; i < 500; i++) { if (ok()) return; await wait(10); }
  assert.fail("timed out waiting for " + ok);
}
function ended(p) {
  assert(!p.dialog.open, "the dialog is still open");
  assert(p.tracks.length > 0 && p.tracks.every((t) => t.stopped), "a camera track is still running");
  assert(!p.video.srcObject, "the video still holds the camera");
}

const denied = (name) => () => Promise.reject(Object.assign(new Error(name), { name }));

const tests = {
  async "nothing is loaded and no camera is opened until a scan starts"() {
    const p = page();
    await wait(20);
    assert.deepStrictEqual([p.loaded, p.fetched, p.asked], [[], [], undefined]);
  },
  async "success fills the form, stops the camera and loads only from /static/"() {
    for (const [show, format] of [["036000291452", "upca"], ["96385074", "ean8"], ["04252614", "upce"], ["4006381333931", "ean13"]]) {
      const p = page({ show });
      p.scan.fire("click");
      await until(() => p.submitted.length);
      ended(p);
      assert.strictEqual(p.asked.video.facingMode, "environment");
      assert.strictEqual(p.asked.audio, false);
      assert.deepStrictEqual(p.loaded, ["/static/zxing_reader.js?v=1"]);
      assert.deepStrictEqual(p.fetched, ["/static/zxing_reader.wasm?v=1"]);
      await wait(250);
      assert.deepStrictEqual(p.submitted, [[format, show]]);
      p.digits.fire("input");
      assert.strictEqual(p.format.value, "", "editing the number must drop the scanned format");
    }
  },
  async "cancel, Escape, page hide and a hidden page each stop the camera"() {
    const ways = {
      cancel: (p) => p.cancel.fire("click"),
      escape: (p) => p.dialog.close(),
      pagehide: (p) => p.window.fire("pagehide"),
      hidden: (p) => { p.document.hidden = true; p.document.fire("visibilitychange"); },
    };
    for (const how of Object.values(ways)) {
      const p = page();
      p.scan.fire("click");
      await p.scanning();
      assert(!p.tracks[0].stopped);
      how(p);
      await wait(20);
      ended(p);
      assert.deepStrictEqual(p.submitted, []);
      assert.strictEqual(p.message.textContent, "");
    }
  },
  async "cancelling during the permission prompt stops a camera that arrives later"() {
    let allow;
    const p = page({ getUserMedia: (p) => new Promise((r) => { allow = () => r(p.stream()); }) });
    p.scan.fire("click");
    p.cancel.fire("click");
    allow();
    await wait(20);
    ended(p);
    assert.deepStrictEqual(p.loaded, []);
  },
  async "cancelling while the decoder loads stays cancelled, and a second scan works"() {
    const p = page({ show: "96385074" });
    p.scan.fire("click");
    await until(() => p.loaded.length);
    p.cancel.fire("click");
    await wait(300);
    ended(p);
    assert.deepStrictEqual(p.submitted, []);
    p.scan.fire("click");
    await until(() => p.submitted.length);
    ended(p);
    assert.strictEqual(p.loaded.length, 1);
  },
  async "errors stop the camera and say what to do"() {
    for (const [options, says] of [
      [{ scriptFails: true }, /could not be loaded/],
      [{ drawFails: true }, /stopped working/],
    ]) {
      const p = page(options);
      p.scan.fire("click");
      await until(() => p.message.textContent);
      ended(p);
      assert.match(p.message.textContent, says);
      assert.match(p.message.textContent, /type the digits/i);
    }
    const p = page();
    p.scan.fire("click");
    await p.scanning();
    p.tracks[0].fire("ended");
    ended(p);
    assert.match(p.message.textContent, /stopped working/);
  },
  async "no camera, no permission and no https each get a message"() {
    for (const [options, says] of [
      [{ getUserMedia: denied("NotAllowedError") }, /not allowed/],
      [{ getUserMedia: denied("NotFoundError") }, /No camera was found/],
      [{ getUserMedia: denied("NotReadableError") }, /could not be started/],
      [{ secure: false, camera: false }, /https/],
      [{ camera: false }, /cannot use the camera/],
    ]) {
      const p = page(options);
      p.scan.fire("click");
      await until(() => p.message.textContent);
      assert(!p.dialog.open);
      assert.match(p.message.textContent, says);
      assert.match(p.message.textContent, /type the digits/i);
    }
  },
};

(async () => {
  let failed = 0;
  for (const [name, run] of Object.entries(tests)) {
    try { await run(); } catch (err) { console.error("FAIL " + name + "\n" + err.stack); failed = 1; }
  }
  // Explicitly, because a scan that was wrongly left running keeps node alive.
  process.exit(failed);
})();
