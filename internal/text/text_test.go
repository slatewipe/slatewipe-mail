package text

import (
	"strings"
	"testing"
)

func TestClean(t *testing.T) {
	tests := map[string]struct{ in, want string }{
		"plain":           {"Your invoice", "Your invoice"},
		"umlauts":         {"Rechnung für März", "Rechnung für März"},
		"escape sequence": {"\x1b[2K\rTotal €1.00", "[2K Total €1.00"},
		"right to left":   {"\u202e00.1€ latoT", "00.1€ latoT"},
		"lines":           {"a\r\n b\tc", "a b c"},
		"invalid UTF-8":   {"a\xffb", "a\ufffdb"},
		"long":            {strings.Repeat("ä", 200), strings.Repeat("ä", 119) + "…"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := Clean(tt.in); got != tt.want {
				t.Errorf("Clean(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
