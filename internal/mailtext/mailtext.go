// Package mailtext turns the text of a mail into a PDF. Some shops write the
// invoice into the mail, but the Slatewipe API only reads PDFs and images.
package mailtext

import (
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

var (
	price = regexp.MustCompile(`\d[.,]\d\d\b`)
	// Links may sign people in, and the whole group can open the PDF.
	link = regexp.MustCompile(`(?i)[<(\[]*\b(?:https?://|www\.)[^\s<>]+[>)\]]*`)
)

// Choose returns the version of the mail that shows an amount, preferably the
// plain one: some shops only put "please view this mail as HTML" there.
func Choose(plain, htmlText string) string {
	fromHTML := FromHTML(htmlText)
	plain = tidy(plain)
	if price.MatchString(plain) || fromHTML == "" || plain != "" && !price.MatchString(fromHTML) {
		return plain
	}
	return fromHTML
}

// FromHTML keeps the visible text, one line per row or paragraph. It never
// loads anything from the internet.
func FromHTML(s string) string {
	var b strings.Builder
	z := html.NewTokenizer(strings.NewReader(s))
	hidden := atom.Atom(0) // inside this element
	for {
		switch z.Next() {
		case html.ErrorToken: // also the normal end
			return tidy(b.String())
		case html.TextToken:
			if hidden == 0 {
				// Line breaks in the source do not matter in HTML.
				text := strings.Map(func(r rune) rune {
					if r == '\n' || r == '\r' || r == '\t' {
						return ' '
					}
					return r
				}, string(z.Text()))
				b.WriteString(text)
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			name, _ := z.TagName()
			tag := atom.Lookup(name)
			if hidden == 0 && slices.Contains([]atom.Atom{atom.Style, atom.Script, atom.Title, atom.Noscript, atom.Template}, tag) {
				hidden = tag
			}
			separate(&b, tag)
		case html.EndTagToken:
			name, _ := z.TagName()
			tag := atom.Lookup(name)
			if tag == hidden {
				hidden = 0
			}
			separate(&b, tag)
		}
	}
}

func separate(b *strings.Builder, tag atom.Atom) {
	switch tag {
	case atom.Br, atom.P, atom.Div, atom.Tr, atom.Table, atom.Li, atom.H1, atom.H2, atom.H3, atom.H4, atom.Hr:
		b.WriteByte('\n')
	case atom.Td, atom.Th:
		b.WriteByte(' ')
	}
}

// tidy removes links, repeated spaces and empty lines.
func tidy(s string) string {
	var lines []string
	for line := range strings.Lines(link.ReplaceAllString(s, "")) {
		if line = strings.Join(strings.Fields(line), " "); line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}
