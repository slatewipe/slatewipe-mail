package main

import (
	"fmt"
	"io"
	"iter"

	"github.com/slatewipe/slatewipe-mail/internal/mailbox"
	"github.com/slatewipe/slatewipe-mail/internal/text"
)

// list prints what a real run would offer to book.
func list(out io.Writer, mails iter.Seq2[mailbox.Mail, error]) error {
	seen := map[string]bool{}
	invoices, unreadable := 0, 0
	for m, err := range mails {
		if err != nil {
			unreadable++
			fmt.Fprintf(out, "!  %s\n", text.Clean(err.Error()))
			continue
		}
		date := "no date   "
		if !m.Date.IsZero() {
			date = m.Date.Format("2006-01-02")
		}
		fmt.Fprintf(out, "%s  %s · %q (rule %d)\n", date, text.Clean(m.From), text.Clean(m.Subject), m.Rule+1)
		for _, a := range m.Invoices {
			note := ""
			if seen[a.Key()] {
				note = " (same file as above, counts once)"
			} else {
				invoices++
			}
			seen[a.Key()] = true
			fmt.Fprintf(out, "            %s, %d KB%s\n", text.Clean(a.Name), (len(a.Data)+1023)/1024, note)
		}
		for _, s := range m.Skipped {
			fmt.Fprintf(out, "            %s: %s\n", text.Clean(s.Name), s.Reason)
		}
		if len(m.Invoices)+len(m.Skipped) == 0 {
			fmt.Fprintln(out, "            no invoice attached. Is it in the text? Then add body = true to the rule")
		}
	}
	fmt.Fprintf(out, "\n%s, up to %s to read.\n", count(invoices, "invoice"), count(invoices, "scan"))
	if unreadable > 0 {
		return fmt.Errorf("%s could not be read", count(unreadable, "mail"))
	}
	return nil
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}
