package mailtext

import (
	"bytes"
	"strings"
	"testing"
)

func TestChoose(t *testing.T) {
	const page = `<html><head><title>T</title><style>a{width:1.00}</style></head><body><table><tr><td>Total</td><td>12,99&nbsp;€</td></tr></table></body></html>`
	tests := map[string]struct{ plain, html, want string }{
		"plain with amount":  {"Total  12.99 EUR\r\n\r\n\r\nBye", page, "Total 12.99 EUR\nBye"},
		"plain says nothing": {"Please view as HTML", page, "Total 12,99 €"},
		"only plain":         {"Hello", "", "Hello"},
		"only HTML":          {"", "<p>Hi<br>you</p>", "Hi\nyou"},
		"no amounts":         {"Hello", "<p>Hi</p>", "Hello"},
		"nothing":            {" \n", "", ""},
		"links, other ways":  {"Total 1.00\nSee HTTPS://Shop.example/a or www.shop.example/login?t=1 now", "", "Total 1.00\nSee or now"},
		"links":              {"Pay 1.00 here: https://shop.example/login?token=abc now\nOpen <https://x.example/a>.", "", "Pay 1.00 here: now\nOpen ."},
	}
	for name, tt := range tests {
		if got := Choose(tt.plain, tt.html); got != tt.want {
			t.Errorf("%s: got %q, want %q", name, got, tt.want)
		}
	}
}

func TestFromHTML(t *testing.T) {
	got := FromHTML("<p>Spotify\n  Premium</p><script>var x = 1.00</script><div>2 &lt; 3<a href=\"https://x.example/?token=1\">Details</a></div><style>")
	if want := "Spotify Premium\n2 < 3Details"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestPDF(t *testing.T) {
	long := strings.Repeat("word ", 40)
	data := PDF("Total (12,99 €) \\ ü 漢\n" + long)
	for _, want := range []string{`(Total \(12,99 \200\) \\ \374 ?) Tj`, "/Count 1 "} {
		if !bytes.Contains(data, []byte(want)) {
			t.Errorf("misses %q", want)
		}
	}
	for line := range bytes.Lines(data) {
		if bytes.HasSuffix(line, []byte("Tj T*\n")) && len(line) > columns+20 {
			t.Errorf("line too long: %s", line)
		}
	}
	if n := bytes.Count(PDF(strings.Repeat("x\n", 5000)), []byte("/Type /Page ")); n != maxPages {
		t.Errorf("%d pages, want %d", n, maxPages)
	}
	if !bytes.HasSuffix(PDF(""), []byte("%%EOF\n")) {
		t.Error("an empty text must also be a PDF")
	}
}
