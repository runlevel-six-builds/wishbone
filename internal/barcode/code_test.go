package barcode

import (
	"errors"
	"testing"
)

func TestParse(t *testing.T) {
	for _, c := range []struct {
		name   string
		raw    string
		format Format
		want   Format
		lookup string
	}{
		{"EAN-13 typed", "4006381333931", "", FormatEAN13, "4006381333931"},
		{"EAN-13 scanned", "4006381333931", FormatEAN13, FormatEAN13, "4006381333931"},
		{"UPC-A typed", "036000291452", "", FormatUPCA, "036000291452"},
		{"UPC-A as printed", " 0 36000-29145 2 ", "", FormatUPCA, "036000291452"},
		{"EAN-8 typed", "96385074", "", FormatEAN8, "96385074"},
		// 04252614 is not valid as EAN-8, so typing it leaves nothing to ask.
		{"UPC-E typed", "04252614", "", FormatUPCE, "042100005264"},
		// The same digits, told apart by what the scanner saw.
		{"ambiguous digits as EAN-8", "01234565", FormatEAN8, FormatEAN8, "01234565"},
		{"ambiguous digits as UPC-E", "01234565", FormatUPCE, FormatUPCE, "012345000065"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := Parse(c.raw, c.format)
			if err != nil {
				t.Fatalf("Parse(%q, %q): %v", c.raw, c.format, err)
			}
			if got.Format != c.want || got.Lookup != c.lookup {
				t.Errorf("got %s, lookup %s; want %s, %s", got.Format, got.Lookup, c.want, c.lookup)
			}
		})
	}
}

func TestParseRefuses(t *testing.T) {
	for _, c := range []struct {
		name   string
		raw    string
		format Format
	}{
		{"empty", "", ""},
		{"letters", "03600029145X", ""},
		{"other digits", "٠٣٦٠٠٠٢٩١٤٥٢", ""},
		{"all zeros", "000000000000", ""},
		{"eleven digits", "03600029145", ""},
		{"fourteen digits", "00036000291452", ""},
		{"EAN-13 check digit", "4006381333932", ""},
		{"UPC-A check digit", "036000291453", ""},
		{"EAN-8 check digit", "96385075", ""},
		{"UPC-E check digit", "04252615", FormatUPCE},
		{"UPC-E number system", "24252614", FormatUPCE},
		{"format and length disagree", "036000291452", FormatEAN13},
		{"unknown format", "036000291452", "qr"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got, err := Parse(c.raw, c.format); !errors.Is(err, ErrInvalid) {
				t.Errorf("Parse(%q, %q) = %+v, %v; want ErrInvalid", c.raw, c.format, got, err)
			}
		})
	}
}

func TestTypedEightDigitsAreNotGuessed(t *testing.T) {
	if _, err := Parse("01234565", ""); !errors.Is(err, ErrAmbiguous) {
		t.Errorf("err = %v, want ErrAmbiguous", err)
	}
}

// One case for each way the last digit places the zeros.
func TestUPCEExpansion(t *testing.T) {
	for _, c := range []struct{ body, want string }{
		{"123450", "01200000345"},
		{"123451", "01210000345"},
		{"123452", "01220000345"},
		{"123453", "01230000045"},
		{"123454", "01234000005"},
		{"123455", "01234500005"},
		{"123459", "01234500009"},
	} {
		found := false
		for check := '0'; check <= '9'; check++ {
			got, ok := expandUPCE("0" + c.body + string(check))
			if got != c.want+string(check) {
				t.Errorf("0%s%c expands to %s, want %s%c", c.body, check, got, c.want, check)
			}
			found = found || ok
		}
		if !found {
			t.Errorf("no check digit makes 0%s valid", c.body)
		}
	}
}

func TestSameNumberPrintedDifferently(t *testing.T) {
	a, _ := Parse("036000291452", FormatUPCA)
	b, _ := Parse("0036000291452", FormatEAN13)
	if a.GTIN == "" || a.GTIN != b.GTIN {
		t.Errorf("UPC-A %q and its EAN-13 %q should be one number", a.GTIN, b.GTIN)
	}
}
