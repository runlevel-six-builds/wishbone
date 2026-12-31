// Package barcode checks retail barcode numbers and looks them up in UPCitemdb's
// free product database.
//
// It has its own small HTTP client on purpose. The one in internal/fetch
// pretends to be a browser and follows redirects, because it reads shops' pages;
// this talks to one documented API at one fixed address and says who it is.
package barcode

import (
	"errors"
	"strings"
)

// Format is how a number was printed. It matters for eight digits: EAN-8 and
// UPC-E are both that long, and the same digits can be two different products.
type Format string

const (
	// FormatUnknown is a number somebody typed, where only its length is known.
	FormatUnknown Format = ""
	FormatEAN13   Format = "ean13"
	FormatEAN8    Format = "ean8"
	FormatUPCA    Format = "upca"
	FormatUPCE    Format = "upce"
)

var (
	// ErrInvalid is a number that is not a barcode in a supported format: wrong
	// characters, wrong length, or a check digit that does not add up.
	ErrInvalid = errors.New("barcode: not a valid barcode number")
	// ErrAmbiguous is eight typed digits that are valid both as EAN-8 and as
	// UPC-E. Only the person holding the product can say which.
	ErrAmbiguous = errors.New("barcode: valid as both EAN-8 and UPC-E")
)

// Code is a checked barcode number.
type Code struct {
	// Digits is the number as printed.
	Digits string
	Format Format
	// Lookup is the number to ask about: UPC-E expanded to UPC-A, everything
	// else as printed.
	Lookup string
	// GTIN is Lookup padded to 14 digits, the form in which numbers printed
	// differently can be compared.
	GTIN string
}

// Clean drops the spaces and hyphens people copy along with a printed number.
func Clean(raw string) string {
	return strings.NewReplacer(" ", "", "-", "", "\u00a0", "", "\t", "").Replace(strings.TrimSpace(raw))
}

// Parse checks a number and works out what to look up. Format is what a scanner
// reported, or FormatUnknown for a typed number.
func Parse(raw string, format Format) (Code, error) {
	d := Clean(raw)
	if !allDigits(d) || strings.Trim(d, "0") == "" {
		return Code{}, ErrInvalid
	}
	if format == FormatUnknown {
		switch len(d) {
		case 13:
			format = FormatEAN13
		case 12:
			format = FormatUPCA
		case 8:
			_, upce := expandUPCE(d)
			switch ean8 := checkDigitOK(d); {
			case ean8 && upce:
				return Code{}, ErrAmbiguous
			case upce:
				format = FormatUPCE
			default:
				format = FormatEAN8
			}
		}
	}

	lookup := d
	switch {
	case format == FormatEAN13 && len(d) == 13,
		format == FormatUPCA && len(d) == 12,
		format == FormatEAN8 && len(d) == 8:
		if !checkDigitOK(d) {
			return Code{}, ErrInvalid
		}
	case format == FormatUPCE && len(d) == 8:
		upca, ok := expandUPCE(d)
		if !ok {
			return Code{}, ErrInvalid
		}
		lookup = upca
	default:
		return Code{}, ErrInvalid
	}
	return Code{Digits: d, Format: format, Lookup: lookup, GTIN: pad14(lookup)}, nil
}

// expandUPCE undoes UPC-E's zero suppression. The last of the six middle digits
// says where the zeros were. The check digit is the UPC-A's, so it can only be
// checked after expanding.
func expandUPCE(d string) (string, bool) {
	if len(d) != 8 || (d[0] != '0' && d[0] != '1') {
		return "", false
	}
	system, m, check := d[:1], d[1:7], d[7:]
	var body string
	switch m[5] {
	case '0', '1', '2':
		body = m[:2] + m[5:] + "0000" + m[2:5]
	case '3':
		body = m[:3] + "00000" + m[3:5]
	case '4':
		body = m[:4] + "00000" + m[4:5]
	default:
		body = m[:5] + "0000" + m[5:]
	}
	upca := system + body + check
	return upca, checkDigitOK(upca)
}

// checkDigitOK applies the GS1 check: weights of 3 and 1 alternating leftwards
// from the digit beside the check digit.
func checkDigitOK(d string) bool {
	sum := 0
	for i := 0; i < len(d)-1; i++ {
		n := int(d[i] - '0')
		if (len(d)-1-i)%2 == 1 {
			n *= 3
		}
		sum += n
	}
	return (10-sum%10)%10 == int(d[len(d)-1]-'0')
}

func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

func pad14(d string) string { return strings.Repeat("0", 14-len(d)) + d }

// normalize puts a number from a response into the same 14-digit form as
// Code.GTIN, or returns "" for something that is not a number of that kind.
func normalize(s string) string {
	d := Clean(s)
	if !allDigits(d) || len(d) < 8 || len(d) > 14 {
		return ""
	}
	return pad14(d)
}
