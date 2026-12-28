package money

import "testing"

func TestParse(t *testing.T) {
	tests := []struct {
		in, currency string
		want         int64 // 0: error
	}{
		{"84.60", "EUR", 8460}, {"84,60", "EUR", 8460}, {" 84 ", "EUR", 8400}, {"0.05", "EUR", 5}, {"500", "JPY", 500},
		{"1.234", "EUR", 0}, {"1,234.50", "EUR", 0}, {"84.6", "EUR", 0}, {"0", "EUR", 0}, {"-5", "EUR", 0}, {"+5", "EUR", 0},
		{"", "EUR", 0}, {"5e3", "EUR", 0}, {"99999999999999999999", "EUR", 0}, {"5.00", "JPY", 0}, {"5.", "JPY", 0}, {".50", "EUR", 0},
		{"1.234", "KWD", 1234}, {"1.23", "KWD", 0},
	}
	for _, tt := range tests {
		if got, err := Parse(tt.in, tt.currency); got != tt.want || (err != nil) != (tt.want == 0) {
			t.Errorf("Parse(%q, %s) = %d, %v, want %d", tt.in, tt.currency, got, err, tt.want)
		}
	}
}

func TestFormat(t *testing.T) {
	for want, got := range map[string]string{
		"84.60 EUR": Format(8460, "EUR"), "0.05 EUR": Format(5, "EUR"), "500 JPY": Format(500, "JPY"), "0.050 KWD": Format(50, "KWD"),
	} {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
