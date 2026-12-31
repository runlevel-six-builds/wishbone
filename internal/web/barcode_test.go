package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"wishbone/internal/barcode"
	"wishbone/internal/config"
)

const barcodeProduct = `{"code":"OK","items":[{"ean":"0036000291452","title":"Facial tissue",
	"description":"Soft <b>and</b> strong.","brand":"Kleenex","model":"K1","color":"White","size":"Large",
	"lowest_recorded_price":1.55,"images":["https://img.example/c.jpg"],
	"offers":[{"link":"https://shop.example/affiliate","price":2.75}]}]}`

// newBarcodeHarness switches barcode lookup on, always pointed at a local fake:
// no test may reach the real service. A nil answer is "not found".
func newBarcodeHarness(t *testing.T, fetchEnabled bool, answer http.HandlerFunc) *harness {
	t.Helper()
	h := newHarnessCfg(t, func(c *config.Config) {
		c.FetchEnabled = fetchEnabled
		c.BarcodeEnabled = true
	})
	if answer == nil {
		answer = says(200, `{"code":"OK","items":[]}`)
	}
	ts := httptest.NewServer(answer)
	t.Cleanup(ts.Close)
	h.srv.barcode = barcode.New(barcode.Options{Endpoint: ts.URL, Timeout: 200 * time.Millisecond})
	return h
}

func says(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		w.Write([]byte(body))
	}
}

func (h *harness) barcodePath() string { return "/lists/" + h.list.ID + "/items/preview/barcode" }

func (h *harness) scan(kv ...string) string {
	h.t.Helper()
	form := url.Values{}
	for i := 0; i < len(kv); i += 2 {
		form.Set(kv[i], kv[i+1])
	}
	rec := h.post(h.barcodePath(), h.ownerSession, form)
	if rec.Code != http.StatusOK {
		h.t.Fatalf("barcode preview = %d", rec.Code)
	}
	body := rec.Body.String()
	// Whatever happened, what comes back is a form that can be saved by hand.
	if !strings.Contains(body, `id="item-form"`) || !strings.Contains(body, "Add to list") {
		h.t.Errorf("no usable form in %s", body)
	}
	return body
}

func (h *harness) itemCount() int {
	h.t.Helper()
	stats, err := h.st.Stats(context.Background())
	if err != nil {
		h.t.Fatal(err)
	}
	return stats.Items
}

func TestBarcodeOffIsInvisible(t *testing.T) {
	h := newHarnessOpt(t, true)
	rec := h.get("/lists/"+h.list.ID+"/items/new", h.ownerSession)
	if got := rec.Header().Get("Content-Security-Policy"); got != baseCSP {
		t.Errorf("CSP = %q, want %q", got, baseCSP)
	}
	if strings.Contains(rec.Body.String(), "arcode") {
		t.Error("the new-item form mentions barcodes")
	}
	if rec := h.post(h.barcodePath(), h.ownerSession, nil); rec.Code != http.StatusNotFound {
		t.Errorf("route answers %d, want 404", rec.Code)
	}
}

func TestBarcodeOn(t *testing.T) {
	for _, fetch := range []bool{true, false} {
		h := newBarcodeHarness(t, fetch, nil)
		h.cfg.Version = "v9.9.9"
		rec := h.get("/lists/"+h.list.ID+"/items/new", h.ownerSession)
		want := strings.Replace(baseCSP, "script-src 'self';", "script-src 'self' 'wasm-unsafe-eval';", 1)
		if got := rec.Header().Get("Content-Security-Policy"); got != want {
			t.Errorf("CSP = %q, want %q", got, want)
		}
		body := rec.Body.String()
		for _, want := range []string{
			"Start from a barcode", "Scan a barcode", `name="barcode"`, `playsinline muted`,
			`src="/static/barcode.js?v=v9.9.9"`,
			`data-decoder="/static/zxing_reader.js?v=v9.9.9"`,
			`data-decoder-wasm="/static/zxing_reader.wasm?v=v9.9.9"`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("fetch %v: the form lacks %q", fetch, want)
			}
		}
		// The decoder is named for barcode.js, not loaded with the page.
		if strings.Contains(body, `src="/static/zxing`) {
			t.Error("the decoder loads with the page")
		}
		if strings.Contains(h.get("/items/"+h.item.ID+"/edit", h.ownerSession).Body.String(), "Start from a barcode") {
			t.Error("the edit form offers a barcode")
		}
	}
}

func TestBarcodeMatchPrefillsAndSavesNothing(t *testing.T) {
	h := newBarcodeHarness(t, true, says(200, barcodeProduct))
	before := h.itemCount()
	body := h.scan("barcode", "036000291452", "format", "upca")

	for _, want := range []string{
		`name="title" value="Facial tissue"`,
		"Brand: Kleenex\nModel: K1\nColor: White\nSize: Large\nBarcode: 036000291452\n\nSoft &lt;b&gt;and&lt;/b&gt; strong.</textarea>",
		`name="image_url" value="https://img.example/c.jpg"`,
		`name="price" value=""`,
		`name="url_raw" value=""`,
		`&#34;title&#34;:&#34;barcode&#34;`,
		"Check that this is the right item", "size and color",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, not := range []string{"<img", "affiliate", "1.55", "2.75"} {
		if strings.Contains(body, not) {
			t.Errorf("the form contains %q", not)
		}
	}
	if got := h.itemCount(); got != before {
		t.Fatalf("a lookup changed the number of items from %d to %d", before, got)
	}

	// Submitting is what creates it. No image_url here: saving would fetch it.
	rec := h.post("/lists/"+h.list.ID+"/items", h.ownerSession, url.Values{
		"title": {"Facial tissue"}, "field_sources": {`{"title":"barcode"}`},
	})
	if rec.Code != http.StatusSeeOther || h.itemCount() != before+1 {
		t.Fatalf("save = %d with %d items", rec.Code, h.itemCount())
	}
	items, err := h.st.LiveItemsForList(context.Background(), h.list.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, it := range items {
		found = found || (it.Title == "Facial tissue" && strings.Contains(it.FieldSources, `"title":"barcode"`))
	}
	if !found {
		t.Error("the saved item does not record barcode as its source")
	}
}

func TestBarcodeClipsToTheFormsLimits(t *testing.T) {
	h := newBarcodeHarness(t, false, says(200, `{"code":"OK","items":[{"ean":"0036000291452",
		"title":"`+strings.Repeat("é", 250)+`","description":"`+strings.Repeat("x", 5000)+`"}]}`))
	body := h.scan("barcode", "036000291452")
	title := regexp.MustCompile(`name="title" value="([^"]*)"`).FindStringSubmatch(body)[1]
	if len(title) != 200 {
		t.Errorf("title is %d bytes, want 200: the server refuses more", len(title))
	}
	descr := regexp.MustCompile(`(?s)name="description"[^>]*>(.*?)</textarea>`).FindStringSubmatch(body)[1]
	if len(descr) > 4000 || !strings.HasPrefix(descr, "Barcode: 036000291452") {
		t.Errorf("description is %d bytes and starts %.40q", len(descr), descr)
	}
}

func TestBarcodeAsksWhichEightDigits(t *testing.T) {
	var asked atomic.Value
	h := newBarcodeHarness(t, false, func(w http.ResponseWriter, r *http.Request) {
		asked.Store(r.URL.Query().Get("upc"))
		w.Write([]byte(`{"code":"OK","items":[]}`))
	})
	body := h.scan("barcode", "0123 4565")
	if asked.Load() != nil {
		t.Errorf("looked up %v without asking which it was", asked.Load())
	}
	for _, want := range []string{"Which kind of barcode is 01234565?",
		`&#34;format&#34;:&#34;ean8&#34;`, `&#34;format&#34;:&#34;upce&#34;`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	h.scan("barcode", "01234565", "format", "ean8")
	if got := asked.Load(); got != "01234565" {
		t.Errorf("EAN-8 looked up as %v", got)
	}
	h.scan("barcode", "01234565", "format", "upce")
	if got := asked.Load(); got != "012345000065" {
		t.Errorf("UPC-E looked up as %v", got)
	}
}

func TestBarcodeSeveralProductsAreOffered(t *testing.T) {
	var calls atomic.Int32
	h := newBarcodeHarness(t, false, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Write([]byte(`{"code":"OK","items":[{"ean":"0036000291452","title":"Mug","color":"Red"},
			{"ean":"0036000291452","title":"Mug","color":"Blue"}]}`))
	})
	for _, choice := range []string{"", "gone"} {
		body := h.scan("barcode", "036000291452", "choice", choice)
		if !strings.Contains(body, "More than one product") || !strings.Contains(body, `name="title" value=""`) {
			t.Errorf("choice %q: one was picked silently, or none offered", choice)
		}
	}
	blue := barcode.Product{Title: "Mug", Color: "Blue"}.ID()
	body := h.scan("barcode", "036000291452", "format", "upca", "choice", blue)
	if !strings.Contains(body, `name="title" value="Mug"`) || !strings.Contains(body, "Color: Blue") {
		t.Error("choosing the blue one did not fill it in")
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("%d lookups, want 1: choosing must not spend quota", n)
	}
}

func TestBarcodeFailuresEachSaySo(t *testing.T) {
	limited := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "7200")
		w.WriteHeader(http.StatusTooManyRequests)
	}
	slow := func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}
	const unavailable = "could not be reached or did not answer properly"
	for _, c := range []struct {
		name   string
		digits string
		answer http.HandlerFunc
		want   string
	}{
		{"invalid", "036000291453", nil, "not a complete barcode number"},
		{"empty", "", nil, "not a complete barcode number"},
		{"not found", "036000291452", nil, "does not know that barcode"},
		{"mismatch", "4006381333931", says(200, barcodeProduct), "does not know that barcode"},
		{"quota", "036000291452", limited, "used up its free barcode lookups for now. They should work again in about 2 hours"},
		{"server error", "036000291452", says(500, ""), unavailable},
		{"malformed", "036000291452", says(200, "{"), unavailable},
		{"timeout", "036000291452", slow, unavailable},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newBarcodeHarness(t, false, c.answer)
			body := h.scan("barcode", c.digits)
			if !strings.Contains(body, c.want) || !strings.Contains(body, "fill in the form below by hand") {
				t.Errorf("no message with %q in %s", c.want, body)
			}
			if !strings.Contains(body, `name="title" value=""`) {
				t.Error("a failed lookup filled something in")
			}
		})
	}
}

func TestBarcodePerUserLimit(t *testing.T) {
	h := newBarcodeHarness(t, false, nil)
	h.scan("barcode", "036000291452")
	for h.srv.barcodeLimiter.Allow(h.owner.ID) {
	}
	if !strings.Contains(h.scan("barcode", "4006381333931"), "a lot of barcodes") {
		t.Error("the per-user limit does not apply")
	}
	if !strings.Contains(h.scan("barcode", "036000291452"), "does not know that barcode") {
		t.Error("a remembered answer costs nothing and should still be given")
	}
}

func TestBarcodeAccess(t *testing.T) {
	var calls atomic.Int32
	h := newBarcodeHarness(t, false, func(http.ResponseWriter, *http.Request) { calls.Add(1) })
	form := url.Values{"barcode": {"036000291452"}}

	if rec := h.post(h.barcodePath(), h.claimerSession, form); rec.Code != http.StatusNotFound {
		t.Errorf("another person's list = %d, want 404", rec.Code)
	}
	if rec := h.postAnonymous(h.barcodePath(), "anon-csrf-key", form); rec.Code != http.StatusSeeOther ||
		!strings.HasPrefix(rec.Header().Get("Location"), "/login") {
		t.Errorf("signed out = %d to %q, want the sign-in page", rec.Code, rec.Header().Get("Location"))
	}
	req := httptest.NewRequest(http.MethodPost, h.barcodePath(), strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: h.ownerSession})
	if rec := serve(h, req); rec.Code != http.StatusForbidden {
		t.Errorf("without a CSRF token = %d, want 403", rec.Code)
	}
	if calls.Load() != 0 {
		t.Error("a refused request reached the provider")
	}
}

func TestBarcodeAnswerDoesNotMoveWithClaims(t *testing.T) {
	h := newBarcodeHarness(t, false, says(200, barcodeProduct))
	before := h.scan("barcode", "036000291452")
	h.addClaims()
	if h.scan("barcode", "036000291452") != before {
		t.Error("the owner's form changed once something was claimed")
	}
}

// The vendored files are what NOTICE says they are, and belong together.
func TestVendoredDecoder(t *testing.T) {
	notice, err := os.ReadFile("../../NOTICE")
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t)
	sums := map[string]string{}
	for path, contentType := range map[string]string{
		"/static/zxing_reader.js":   "javascript",
		"/static/zxing_reader.wasm": "application/wasm",
	} {
		rec := h.get(path, "")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), contentType) {
			t.Errorf("%s = %d %s", path, rec.Code, rec.Header().Get("Content-Type"))
		}
		sum := sha256.Sum256(rec.Body.Bytes())
		sums[path] = hex.EncodeToString(sum[:])
		if !strings.Contains(string(notice), "internal/web"+path) || !strings.Contains(string(notice), sums[path]) {
			t.Errorf("NOTICE does not list %s with SHA-256 %s", path, sums[path])
		}
	}
	js := h.get("/static/zxing_reader.js", "").Body.String()
	if !strings.Contains(js, sums["/static/zxing_reader.wasm"]) {
		t.Error("the script was built for a different wasm file")
	}
	for _, path := range []string{"/static/barcode.js", "/sw.js"} {
		if body := h.get(path, "").Body.String(); strings.Contains(body, "https://") ||
			(path == "/sw.js" && strings.Contains(body, "zxing")) {
			t.Errorf("%s names a remote origin, or precaches the decoder", path)
		}
	}
}

// TestScannerScript runs barcode.js, with the real vendored decoder, against a
// stand-in page and camera; see testdata/barcode_scan.js. Go cannot run a
// browser script, so this needs node, and is skipped where there is none.
func TestScannerScript(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, node, "testdata/barcode_scan.js").CombinedOutput()
	if err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}
