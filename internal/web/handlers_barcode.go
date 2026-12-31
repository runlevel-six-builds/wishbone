package web

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"wishbone/internal/barcode"
	"wishbone/internal/extract"
	"wishbone/internal/web/templates"
)

// handleBarcodePreview looks a barcode number up and re-renders the form,
// filled in when there is one clear answer. It saves nothing. Registered only
// when barcode lookup is switched on.
//
// Every outcome is a 200 with a message above a usable form, because htmx does
// not put an error response on the page.
func (s *Server) handleBarcodePreview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := userFrom(ctx)
	l, err := s.st.ListByID(ctx, chi.URLParam(r, "listID"))
	if err != nil || l.OwnerID != u.ID {
		s.renderNotFound(w, r)
		return
	}
	opts, err := s.categoryOptions(ctx, nil)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	f := templates.ItemFormData{
		ListID:         l.ID,
		Quantity:       1,
		Currency:       "USD",
		Categories:     opts,
		CategoryID:     defaultCategoryID(opts),
		FetchEnabled:   s.ex.Enabled(),
		BarcodeEnabled: true,
		Sources:        map[string]string{},
		Errors:         map[string]string{},
	}
	s.startFromBarcode(ctx, &f, u.ID, r.PostFormValue("barcode"),
		barcode.Format(r.PostFormValue("format")), r.PostFormValue("choice"))
	s.render(w, r, http.StatusOK, templates.ItemFormBody(s.page(w, r, ""), f))
}

// startFromBarcode looks a number up and puts the outcome on the form.
func (s *Server) startFromBarcode(ctx context.Context, f *templates.ItemFormData, userID, raw string, format barcode.Format, choice string) {
	b := &templates.BarcodeResult{}
	f.Barcode = b

	code, err := barcode.Parse(raw, format)
	if errors.Is(err, barcode.ErrAmbiguous) {
		b.Digits = barcode.Clean(raw)
		b.Ambiguous = true
		return
	}
	if err != nil {
		b.Problem = "That is not a complete barcode number. Check the digits, including any small ones at either end: there should be 8, 12 or 13."
		return
	}
	b.Digits, b.Format = code.Digits, string(code.Format)

	products, ok, err := s.barcode.Cached(code)
	if !ok {
		if !s.barcodeLimiter.Allow(userID) {
			b.Problem = "You have looked up a lot of barcodes in a short time. Wait a few minutes and try again."
			return
		}
		products, err = s.barcode.Lookup(ctx, code)
	}
	if err != nil {
		b.Problem = s.barcodeProblem(err)
		return
	}

	product := products[0]
	if len(products) > 1 {
		found := false
		for _, p := range products {
			if p.ID() == choice {
				product, found = p, true
			}
		}
		// No choice yet, or one that is no longer among the answers: ask, and
		// never settle for the first.
		if !found {
			for _, p := range products {
				b.Choices = append(b.Choices, templates.BarcodeChoice{
					ID: p.ID(), Title: p.Title, Detail: barcodeDetail(p),
				})
			}
			return
		}
	}

	b.Found = true
	f.Title = clipBytes(product.Title, 200)
	f.Descr = barcodeDescription(product, code)
	f.ImageURL = product.ImageURL
	f.Sources["title"] = extract.SourceBarcode
	f.Sources["description"] = extract.SourceBarcode
	if f.ImageURL != "" {
		f.Sources["images"] = extract.SourceBarcode
	}
}

// barcodeProblem words a failed lookup for the person who asked.
func (s *Server) barcodeProblem(err error) string {
	var paused *barcode.PausedError
	switch {
	case errors.Is(err, barcode.ErrNotFound):
		return "The product database does not know that barcode. Plenty of real products are missing from it."
	case errors.As(err, &paused):
		s.log.Info("barcode lookup paused", slog.Time("until", paused.Until))
		return "This Wishbone has used up its free barcode lookups for now. They should work again in about " +
			roughWait(time.Until(paused.Until)) + "."
	default:
		// Logged as well as shown: a lookup that fails for everyone is for
		// whoever runs this to notice.
		s.log.Warn("barcode lookup failed", slog.Any("err", err))
		return "The product database could not be reached or did not answer properly. That is not about your barcode; try again later."
	}
}

func roughWait(d time.Duration) string {
	if minutes := int(math.Ceil(d.Minutes())); minutes <= 1 {
		return "a minute"
	} else if minutes < 90 {
		return strconv.Itoa(minutes) + " minutes"
	}
	return strconv.Itoa(int(math.Round(d.Hours()))) + " hours"
}

func barcodeDetail(p barcode.Product) string {
	var parts []string
	for _, v := range []string{p.Brand, p.Model, p.Color, p.Size} {
		if v != "" {
			parts = append(parts, v)
		}
	}
	return strings.Join(parts, ", ")
}

// barcodeDescription puts the short facts and the number first, so that when
// something has to be cut off it is the end of the provider's own prose.
func barcodeDescription(p barcode.Product, code barcode.Code) string {
	var b strings.Builder
	for _, line := range []struct{ label, value string }{
		{"Brand", p.Brand},
		{"Model", p.Model},
		{"Color", p.Color},
		{"Size", p.Size},
		{"Barcode", code.Digits},
	} {
		if line.value != "" {
			b.WriteString(line.label + ": " + line.value + "\n")
		}
	}
	if p.Description != "" {
		b.WriteString("\n" + p.Description)
	}
	return clipBytes(b.String(), 4000)
}

// clipBytes is clip measured in bytes, which is how the server counts a title
// and never less than how a browser counts maxlength.
func clipBytes(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return strings.TrimSpace(s[:max])
}
