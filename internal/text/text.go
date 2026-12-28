// Package text makes text from mails safe to print.
package text

import (
	"strings"
	"unicode"
)

const maxLength = 120

// Clean returns s on one line, without control and formatting characters and
// not longer than 120 characters.
func Clean(s string) string {
	s = Line(s)
	if r := []rune(s); len(r) > maxLength {
		return string(r[:maxLength-1]) + "…"
	}
	return s
}

// Line is Clean without the limit. Mails come from anyone: without this, a
// subject could move the cursor or reverse the text and make the terminal show
// a different amount.
func Line(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case !unicode.IsPrint(r): // control, format and invalid characters
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}
