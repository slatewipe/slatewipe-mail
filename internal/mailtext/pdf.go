package mailtext

import (
	"bytes"
	"fmt"
	"strings"
	"unicode"

	"golang.org/x/text/encoding/charmap"
)

const (
	columns  = 95 // of Courier 9 on A4
	rows     = 65
	maxPages = 5 // Slatewipe reads no more
)

// PDF writes text on A4 pages. The font is one that every PDF program has, so
// it only knows Western European letters; others become "?".
func PDF(text string) []byte {
	lines := wrap(text)
	lines = lines[:min(len(lines), rows*maxPages)]
	pages := max(1, (len(lines)+rows-1)/rows)

	// Objects: 1 catalog, 2 page tree, 3 font, then a page and its content.
	var kids strings.Builder
	for i := range pages {
		fmt.Fprintf(&kids, "%d 0 R ", 4+2*i)
	}
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		fmt.Sprintf("<< /Type /Pages /Kids [ %s] /Count %d >>", kids.String(), pages),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Courier /Encoding /WinAnsiEncoding >>",
	}
	for i := range pages {
		var c strings.Builder
		c.WriteString("BT /F1 9 Tf 12 TL 40 790 Td\n")
		for _, line := range lines[min(len(lines), i*rows):min(len(lines), (i+1)*rows)] {
			fmt.Fprintf(&c, "(%s) Tj T*\n", encode(line))
		}
		c.WriteString("ET")
		objects = append(objects,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [ 0 0 595 842 ] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", 5+2*i),
			fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", c.Len(), c.String()))
	}

	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects))
	for i, o := range objects {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, o := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return b.Bytes()
}

func wrap(text string) []string {
	var lines []string
	for line := range strings.SplitSeq(text, "\n") {
		r := []rune(line)
		for len(r) > columns {
			cut := columns
			for i := columns; i > columns/2; i-- {
				if r[i] == ' ' {
					cut = i
					break
				}
			}
			lines = append(lines, string(r[:cut]))
			r = []rune(strings.TrimLeft(string(r[cut:]), " "))
		}
		lines = append(lines, string(r))
	}
	return lines
}

// encode writes a line as a PDF string in Windows-1252.
func encode(line string) string {
	var b strings.Builder
	for _, r := range line {
		c, ok := charmap.Windows1252.EncodeRune(r)
		switch {
		case unicode.IsSpace(r):
			c = ' '
		case unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Mn, r):
			continue // invisible
		case !ok || c < ' ':
			c = '?'
		}
		if c == '(' || c == ')' || c == '\\' {
			b.WriteByte('\\')
		}
		if c < 0x7f {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, `\%03o`, c)
		}
	}
	return b.String()
}
