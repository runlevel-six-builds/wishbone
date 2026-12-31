package barcode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultEndpoint = "https://api.upcitemdb.com/prod/trial/lookup"
	userAgent       = "Wishbone (self-hosted family wishlist)"

	defaultTimeout   = 5 * time.Second
	maxResponseBytes = 1 << 20

	// The free service allows a hundred lookups a day for the whole instance, so
	// answers are kept. "Not found" is kept for less time: products get added.
	foundTTL    = 7 * 24 * time.Hour
	notFoundTTL = 24 * time.Hour
	maxCached   = 500

	// How long to stay away after a 429 that does not say, and the longest one
	// is believed for. The quota is daily, so no honest answer is longer.
	defaultPause = time.Minute
	maxPause     = 24 * time.Hour

	maxProducts = 10
)

var (
	// ErrNotFound means the service answered, and does not know the number.
	ErrNotFound = errors.New("barcode: no product with that number")
	// ErrUnavailable means there was no usable answer. It is never cached.
	ErrUnavailable = errors.New("barcode: lookup service unavailable")
)

// PausedError means the service said to stop asking, and until when.
type PausedError struct{ Until time.Time }

func (e *PausedError) Error() string {
	return "barcode: lookups paused until " + e.Until.UTC().Format(time.RFC3339)
}

// Product is what a lookup keeps. Prices and offers are left out on purpose:
// the prices are historical and the offer links can be affiliate redirects.
type Product struct {
	Title       string
	Brand       string
	Model       string
	Color       string
	Size        string
	Description string
	// ImageURL is the first usable https picture address, or empty.
	ImageURL string
}

// ID identifies a product among several that share a number, so a choice made on
// screen names the product rather than its position in a list.
func (p Product) ID() string {
	sum := sha256.Sum256([]byte(p.identity()))
	return hex.EncodeToString(sum[:8])
}

func (p Product) identity() string {
	return strings.ToLower(strings.Join([]string{p.Title, p.Brand, p.Model, p.Color, p.Size}, "\x00"))
}

// Options are for tests; the zero value is what the app runs with. The endpoint
// is deliberately not something an operator can configure.
type Options struct {
	Endpoint string
	Timeout  time.Duration
	Now      func() time.Time
}

// Client looks numbers up, remembers the answers, and stops asking when told to.
type Client struct {
	endpoint string
	http     *http.Client
	now      func() time.Time

	// upstream admits one request at a time. The service limits bursts, and a
	// second request for the same number should find the first one's answer.
	upstream chan struct{}

	mu          sync.Mutex
	cache       map[string]cached
	pausedUntil time.Time
}

type cached struct {
	products []Product // empty for a remembered "not found"
	expires  time.Time
}

func New(o Options) *Client {
	if o.Endpoint == "" {
		o.Endpoint = defaultEndpoint
	}
	if o.Timeout <= 0 {
		o.Timeout = defaultTimeout
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Client{
		endpoint: o.Endpoint,
		now:      o.Now,
		http: &http.Client{
			Timeout: o.Timeout,
			// A redirect would take the number somewhere nobody agreed to. It is
			// handed back as it is, and being neither 200 nor 404, it fails.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
			Transport: &http.Transport{
				Proxy:                  http.ProxyFromEnvironment,
				MaxResponseHeaderBytes: 64 << 10,
				IdleConnTimeout:        30 * time.Second,
				ForceAttemptHTTP2:      true,
			},
		},
		upstream: make(chan struct{}, 1),
		cache:    map[string]cached{},
	}
}

// Cached answers from memory alone. ok is false when the number would have to be
// asked about; otherwise the result is what Lookup would return.
func (c *Client) Cached(code Code) (products []Product, ok bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, hit := c.cache[code.GTIN]
	if !hit || !c.now().Before(e.expires) {
		return nil, false, nil
	}
	if len(e.products) == 0 {
		return nil, true, ErrNotFound
	}
	return e.products, true, nil
}

// Lookup returns the different products sold under a number, at least one when
// the error is nil. Errors are ErrNotFound, *PausedError, or wrap ErrUnavailable.
// It never retries: a retry spends quota the whole family shares.
func (c *Client) Lookup(ctx context.Context, code Code) ([]Product, error) {
	select {
	case c.upstream <- struct{}{}:
		defer func() { <-c.upstream }()
	case <-ctx.Done():
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, ctx.Err())
	}

	// Checked with the turn held, so whatever the previous request learned
	// (this answer, or a 429) counts.
	if products, ok, err := c.Cached(code); ok {
		return products, err
	}
	c.mu.Lock()
	until := c.pausedUntil
	c.mu.Unlock()
	if c.now().Before(until) {
		return nil, &PausedError{Until: until}
	}

	products, err := c.ask(ctx, code)
	switch {
	case err == nil:
		c.remember(code.GTIN, products, foundTTL)
	case errors.Is(err, ErrNotFound):
		c.remember(code.GTIN, nil, notFoundTTL)
	}
	return products, err
}

func (c *Client) remember(key string, products []Product, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if _, ok := c.cache[key]; !ok && len(c.cache) >= maxCached {
		soonest := ""
		for k, e := range c.cache {
			if !now.Before(e.expires) {
				delete(c.cache, k)
			} else if soonest == "" || e.expires.Before(c.cache[soonest].expires) {
				soonest = k
			}
		}
		if len(c.cache) >= maxCached {
			delete(c.cache, soonest)
		}
	}
	c.cache[key] = cached{products: products, expires: now.Add(ttl)}
}

// response is the part of the documented answer that is used.
type response struct {
	Code  string `json:"code"`
	Items []struct {
		EAN         string   `json:"ean"`
		UPC         string   `json:"upc"`
		GTIN        string   `json:"gtin"`
		Title       string   `json:"title"`
		Description string   `json:"description"`
		Brand       string   `json:"brand"`
		Model       string   `json:"model"`
		Color       string   `json:"color"`
		Size        string   `json:"size"`
		Images      []string `json:"images"`
	} `json:"items"`
}

func (c *Client) ask(ctx context.Context, code Code) ([]Product, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		c.endpoint+"?"+url.Values{"upc": {code.Lookup}}.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")

	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer res.Body.Close()

	if res.StatusCode == http.StatusTooManyRequests {
		until := c.pause(res.Header)
		return nil, &PausedError{Until: until}
	}

	body, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if len(body) > maxResponseBytes {
		return nil, fmt.Errorf("%w: response over %d bytes", ErrUnavailable, maxResponseBytes)
	}
	var out response
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("%w: status %d: %w", ErrUnavailable, res.StatusCode, err)
	}

	// The service's own code has to agree with the status, so that a proxy's or
	// a moved API's bare 404 is not remembered as "no such product". A number it
	// calls invalid has already passed the same check here, and what that means
	// (a shop's internal range, usually) is that it will never have it.
	switch {
	case res.StatusCode == http.StatusOK && out.Code == "OK":
	case res.StatusCode == http.StatusNotFound && out.Code == "NOT_FOUND",
		res.StatusCode == http.StatusBadRequest && out.Code == "INVALID_UPC":
		return nil, ErrNotFound
	default:
		return nil, fmt.Errorf("%w: status %d, code %q", ErrUnavailable, res.StatusCode, ellipsis(out.Code, 40))
	}

	products := matching(out, code.GTIN)
	if len(products) == 0 {
		return nil, ErrNotFound
	}
	return products, nil
}

// matching keeps the products that really carry the number, each one once.
func matching(out response, gtin string) []Product {
	var products []Product
	seen := map[string]bool{}
	for _, it := range out.Items {
		if normalize(it.EAN) != gtin && normalize(it.UPC) != gtin && normalize(it.GTIN) != gtin {
			continue
		}
		p := Product{
			Title:       tidy(it.Title, 300),
			Brand:       tidy(it.Brand, 100),
			Model:       tidy(it.Model, 100),
			Color:       tidy(it.Color, 100),
			Size:        tidy(it.Size, 100),
			Description: tidy(it.Description, 4000),
			ImageURL:    firstHTTPS(it.Images),
		}
		if p.Title == "" {
			p.Title = strings.TrimSpace(p.Brand + " " + p.Model)
		}
		if p.Title == "" || seen[p.identity()] {
			continue
		}
		seen[p.identity()] = true
		if products = append(products, p); len(products) == maxProducts {
			break
		}
	}
	return products
}

// tidy makes one line of provider text and bounds it.
func tidy(s string, max int) string { return ellipsis(strings.Join(strings.Fields(s), " "), max) }

func ellipsis(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return strings.TrimSpace(string(r[:max-1])) + "…"
}

func firstHTTPS(images []string) string {
	for _, raw := range images {
		raw = strings.TrimSpace(raw)
		u, err := url.Parse(raw)
		if err == nil && strings.EqualFold(u.Scheme, "https") && u.Hostname() != "" &&
			u.User == nil && len(raw) <= 2000 {
			return raw
		}
	}
	return ""
}

// pause records how long a 429 asked for and returns the moment it ends.
//
// Retry-After is about this refusal and wins. X-RateLimit-Reset is when the
// day's allowance comes back, so it decides when there is no Retry-After, and
// also when the allowance is gone and it is the later of the two.
func (c *Client) pause(h http.Header) time.Time {
	now := c.now()
	until := retryTime(h.Get("Retry-After"), now)
	reset := retryTime(h.Get("X-RateLimit-Reset"), now)
	spent := strings.TrimSpace(h.Get("X-RateLimit-Remaining")) == "0"
	if !until.After(now) || (spent && reset.After(until)) {
		until = reset
	}
	if !until.After(now) {
		until = now.Add(defaultPause)
	}
	if limit := now.Add(maxPause); until.After(limit) {
		until = limit
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.pausedUntil = until
	return until
}

// retryTime reads either header: seconds from now, a Unix time, or an HTTP date.
// The zero time means it said nothing usable.
func retryTime(v string, now time.Time) time.Time {
	v = strings.TrimSpace(v)
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		switch {
		case n <= 0:
			return time.Time{}
		case n >= 1_000_000_000:
			return time.Unix(n, 0)
		default:
			return now.Add(time.Duration(n) * time.Second)
		}
	}
	if t, err := http.ParseTime(v); err == nil {
		return t
	}
	return time.Time{}
}
