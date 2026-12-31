package barcode

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const match = `{"code":"OK","total":1,"offset":0,"items":[{
	"ean":"0036000291452","upc":"036000291452","title":"Facial tissue",
	"description":"Soft.","brand":"Kleenex","model":"K1","color":"White","size":"Large",
	"lowest_recorded_price":1.5,
	"images":["http://img.example/a.jpg","https:///b.jpg","https://img.example/c.jpg"],
	"offers":[{"link":"https://shop.example/affiliate","price":2}]}]}`

// provider is a stand-in for the real service. Its answer can be changed
// between calls, and it counts them.
type provider struct {
	*httptest.Server
	calls  atomic.Int32
	answer func(w http.ResponseWriter, r *http.Request)
}

func newProvider(t *testing.T, status int, body string) *provider {
	t.Helper()
	p := &provider{}
	p.set(status, body)
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.calls.Add(1)
		p.answer(w, r)
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *provider) set(status int, body string) {
	p.answer = func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		w.Write([]byte(body))
	}
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func setup(t *testing.T, status int, body string) (*provider, *Client, *clock) {
	t.Helper()
	p := newProvider(t, status, body)
	ck := &clock{t: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	return p, New(Options{Endpoint: p.URL, Now: ck.now}), ck
}

func code(t *testing.T, raw string) Code {
	t.Helper()
	c, err := Parse(raw, "")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestLookupMatch(t *testing.T) {
	p, c, _ := setup(t, 200, match)
	inner := p.answer
	p.answer = func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.RawQuery != "upc=036000291452" {
			t.Errorf("request was %s ?%s", r.Method, r.URL.RawQuery)
		}
		if ua := r.UserAgent(); !strings.Contains(ua, "Wishbone") || strings.Contains(ua, "Mozilla") {
			t.Errorf("User-Agent = %q", ua)
		}
		inner(w, r)
	}
	got, err := c.Lookup(t.Context(), code(t, "036000291452"))
	if err != nil {
		t.Fatal(err)
	}
	want := Product{Title: "Facial tissue", Brand: "Kleenex", Model: "K1", Color: "White",
		Size: "Large", Description: "Soft.", ImageURL: "https://img.example/c.jpg"}
	if len(got) != 1 || got[0] != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestDefaultEndpointIsTheFixedHTTPSHost(t *testing.T) {
	if got := New(Options{}).endpoint; got != "https://api.upcitemdb.com/prod/trial/lookup" {
		t.Errorf("endpoint = %q", got)
	}
}

func TestUPCEIsLookedUpExpanded(t *testing.T) {
	p, c, _ := setup(t, 200, "")
	p.answer = func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("upc"); got != "042100005264" {
			t.Errorf("asked about %s", got)
		}
		w.Write([]byte(`{"code":"OK","items":[{"gtin":"00042100005264","title":"Thing"}]}`))
	}
	if _, err := c.Lookup(t.Context(), code(t, "04252614")); err != nil {
		t.Error(err)
	}
}

func TestOnlyTheSameNumberIsAccepted(t *testing.T) {
	_, c, _ := setup(t, 200, `{"code":"OK","items":[{"ean":"4006381333931","upc":"","title":"Something else"}]}`)
	if got, err := c.Lookup(t.Context(), code(t, "036000291452")); !errors.Is(err, ErrNotFound) {
		t.Errorf("got %+v, %v; want ErrNotFound", got, err)
	}
}

func TestSeveralProducts(t *testing.T) {
	_, c, _ := setup(t, 200, `{"code":"OK","items":[
		{"upc":"036000291452","title":"Mug","color":"Red"},
		{"ean":"0036000291452","title":"MUG","color":"red"},
		{"ean":"0036000291452","title":"Mug","color":"Blue"},
		{"ean":"4006381333931","title":"Not this"}]}`)
	got, err := c.Lookup(t.Context(), code(t, "036000291452"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Color != "Red" || got[1].Color != "Blue" || got[0].ID() == got[1].ID() {
		t.Errorf("got %+v, want the red and the blue one", got)
	}
}

func TestNotFoundIsRememberedForAWhile(t *testing.T) {
	for name, a := range map[string]struct {
		status int
		body   string
	}{
		"no items":    {200, `{"code":"OK","total":0,"items":[]}`},
		"not found":   {404, `{"code":"NOT_FOUND","message":"No match"}`},
		"invalid upc": {400, `{"code":"INVALID_UPC","message":"No"}`},
	} {
		t.Run(name, func(t *testing.T) {
			p, c, ck := setup(t, a.status, a.body)
			for range 3 {
				if _, err := c.Lookup(t.Context(), code(t, "036000291452")); !errors.Is(err, ErrNotFound) {
					t.Fatalf("err = %v, want ErrNotFound", err)
				}
			}
			if n := p.calls.Load(); n != 1 {
				t.Errorf("%d calls, want 1", n)
			}
			ck.t = ck.t.Add(notFoundTTL)
			p.set(200, match)
			if _, err := c.Lookup(t.Context(), code(t, "036000291452")); err != nil {
				t.Errorf("after expiry: %v", err)
			}
		})
	}
}

func TestMatchesAreCachedAndExpire(t *testing.T) {
	p, c, ck := setup(t, 200, match)
	// The same number as UPC-A and as EAN-13 is one entry, and one lookup when
	// asked for at the same moment.
	var wg sync.WaitGroup
	for i := range 8 {
		raw := []string{"036000291452", "0036000291452"}[i%2]
		wg.Add(1)
		go func() {
			defer wg.Done()
			cd, _ := Parse(raw, "")
			if _, err := c.Lookup(t.Context(), cd); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := p.calls.Load(); n != 1 {
		t.Errorf("%d calls, want 1", n)
	}
	ck.t = ck.t.Add(foundTTL)
	if _, err := c.Lookup(t.Context(), code(t, "036000291452")); err != nil {
		t.Fatal(err)
	}
	if n := p.calls.Load(); n != 2 {
		t.Errorf("%d calls after expiry, want 2", n)
	}
}

func TestCacheIsBounded(t *testing.T) {
	_, c, ck := setup(t, 200, match)
	for i := range maxCached + 50 {
		ck.t = ck.t.Add(time.Second)
		c.remember(strconv.Itoa(i), []Product{{Title: "x"}}, foundTTL)
	}
	if len(c.cache) != maxCached {
		t.Errorf("%d entries, want %d", len(c.cache), maxCached)
	}
	if _, ok := c.cache["0"]; ok {
		t.Error("the oldest entry outlived newer ones")
	}
}

func TestTemporaryErrorsAreNotCached(t *testing.T) {
	for name, a := range map[string]struct {
		status int
		body   string
	}{
		"server error":   {500, `{"code":"SERVER_ERR"}`},
		"malformed":      {200, `{"code":"OK","items":[`},
		"empty object":   {200, `{}`},
		"html":           {200, `<html>maintenance</html>`},
		"oversized":      {200, `{"code":"OK","items":[],"x":"` + strings.Repeat("a", maxResponseBytes) + `"}`},
		"somebody's 404": {404, `{"message":"no such page"}`},
	} {
		t.Run(name, func(t *testing.T) {
			p, c, _ := setup(t, a.status, a.body)
			if _, err := c.Lookup(t.Context(), code(t, "036000291452")); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("err = %v, want ErrUnavailable", err)
			}
			if n := p.calls.Load(); n != 1 {
				t.Errorf("%d calls; a failure must not be retried", n)
			}
			p.set(200, match)
			if _, err := c.Lookup(t.Context(), code(t, "036000291452")); err != nil {
				t.Errorf("once it recovered: %v", err)
			}
		})
	}
}

func TestTimeout(t *testing.T) {
	p := newProvider(t, 200, "")
	release := make(chan struct{})
	p.answer = func(http.ResponseWriter, *http.Request) { <-release }
	t.Cleanup(func() { close(release) }) // before the server's own Close
	c := New(Options{Endpoint: p.URL, Timeout: 50 * time.Millisecond})
	if _, err := c.Lookup(t.Context(), code(t, "036000291452")); !errors.Is(err, ErrUnavailable) {
		t.Errorf("err = %v, want ErrUnavailable", err)
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	other := newProvider(t, 200, match)
	p, c, _ := setup(t, 200, "")
	p.answer = func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, http.StatusFound) }
	if _, err := c.Lookup(t.Context(), code(t, "036000291452")); !errors.Is(err, ErrUnavailable) {
		t.Errorf("err = %v, want ErrUnavailable", err)
	}
	if other.calls.Load() != 0 {
		t.Error("the redirect was followed")
	}
}

func TestPauseAfter429(t *testing.T) {
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	epoch := func(d time.Duration) string { return fmt.Sprint(start.Add(d).Unix()) }
	for name, a := range map[string]struct {
		headers map[string]string
		want    time.Duration
	}{
		"retry-after seconds": {map[string]string{"Retry-After": "120"}, 2 * time.Minute},
		"retry-after date":    {map[string]string{"Retry-After": start.Add(time.Hour).Format(http.TimeFormat)}, time.Hour},
		"reset":               {map[string]string{"X-RateLimit-Reset": epoch(5 * time.Hour)}, 5 * time.Hour},
		"burst, day not spent": {map[string]string{"Retry-After": "30", "X-RateLimit-Remaining": "60",
			"X-RateLimit-Reset": epoch(5 * time.Hour)}, 30 * time.Second},
		"day spent": {map[string]string{"Retry-After": "30", "X-RateLimit-Remaining": "0",
			"X-RateLimit-Reset": epoch(5 * time.Hour)}, 5 * time.Hour},
		"nothing said":  {nil, defaultPause},
		"in the past":   {map[string]string{"X-RateLimit-Reset": epoch(-time.Hour)}, defaultPause},
		"absurdly long": {map[string]string{"Retry-After": "999999999"}, maxPause},
	} {
		t.Run(name, func(t *testing.T) {
			p, c, ck := setup(t, 200, match)
			if _, err := c.Lookup(t.Context(), code(t, "036000291452")); err != nil {
				t.Fatal(err)
			}
			p.answer = func(w http.ResponseWriter, _ *http.Request) {
				for k, v := range a.headers {
					w.Header().Set(k, v)
				}
				w.WriteHeader(http.StatusTooManyRequests)
			}
			// The 429, then a different number during the pause.
			for _, raw := range []string{"4006381333931", "96385074"} {
				var paused *PausedError
				if _, err := c.Lookup(t.Context(), code(t, raw)); !errors.As(err, &paused) {
					t.Fatalf("%s: err = %v, want PausedError", raw, err)
				} else if got := paused.Until.Sub(start); got != a.want {
					t.Errorf("paused for %v, want %v", got, a.want)
				}
			}
			if n := p.calls.Load(); n != 2 {
				t.Errorf("%d calls, want 2: nothing may be sent during the pause", n)
			}
			if _, err := c.Lookup(t.Context(), code(t, "036000291452")); err != nil {
				t.Errorf("a remembered answer should survive the pause: %v", err)
			}
			ck.t = ck.t.Add(a.want)
			p.set(200, `{"code":"OK","items":[]}`)
			if _, err := c.Lookup(t.Context(), code(t, "96385074")); !errors.Is(err, ErrNotFound) {
				t.Errorf("after the pause: %v", err)
			}
		})
	}
}
