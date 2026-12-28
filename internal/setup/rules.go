package setup

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/slatewipe/slatewipe-mail/internal/book"
	"github.com/slatewipe/slatewipe-mail/internal/config"
	"github.com/slatewipe/slatewipe-mail/internal/mailbox"
	"github.com/slatewipe/slatewipe-mail/internal/slatewipe"
	"github.com/slatewipe/slatewipe-mail/internal/text"
)

const maxSenders = 20

// rules asks which mails go to which group.
func (s *Setup) rules(ctx context.Context, c *config.Config, senders []mailbox.Sender, groups []slatewipe.Group) error {
	c.Rules = slices.Clone(c.Rules) // the caller keeps the present settings
	s.Term.Printf("\n3/3  Which mails go to which group? The first rule that fits a mail counts.\n")
	for {
		if len(c.Rules) == 0 {
			r, err := s.rule(ctx, config.Rule{}, c.Mail.Folder, senders, groups)
			if err != nil {
				return err
			}
			c.Rules = []config.Rule{r}
		}
		c.SortRules()
		s.Term.Printf("\n     Your rules:\n")
		for i, r := range c.Rules {
			s.Term.Printf("     %d) %s\n        → %s\n", i+1, text.Line(r.String()), target(r, groups))
		}
		answer, err := s.Term.Ask(ctx, "     [a]dd  [c]hange  [r]emove  or Enter to save: ")
		if err != nil {
			return err
		}
		switch answer {
		case "a":
			r, err := s.rule(ctx, config.Rule{}, c.Mail.Folder, senders, groups)
			if err != nil {
				return err
			}
			c.Rules = append(c.Rules, r)
		case "c", "r":
			i, err := s.which(ctx, len(c.Rules))
			if err != nil {
				return err
			}
			if answer == "r" {
				c.Rules = slices.Delete(c.Rules, i, i+1)
				continue
			}
			if c.Rules[i], err = s.rule(ctx, c.Rules[i], c.Mail.Folder, senders, groups); err != nil {
				return err
			}
		case "":
			if err := check(*c, groups); err != nil {
				s.Term.Printf("     ! %s\n", text.Line(err.Error()))
				continue
			}
			return nil
		}
	}
}

func (s *Setup) which(ctx context.Context, n int) (int, error) {
	if n == 1 {
		return 0, nil
	}
	i := 0
	_, err := s.Term.Field(ctx, "Number of the rule", "", func(v string) (err error) {
		if i, err = strconv.Atoi(v); err != nil || i < 1 || i > n {
			return fmt.Errorf("type a number from 1 to %d", n)
		}
		return nil
	})
	return i - 1, err
}

// check also finds groups and members that have changed since the last setup.
func check(c config.Config, groups []slatewipe.Group) error {
	if err := c.CheckRules(); err != nil {
		return err
	}
	for i, r := range c.Rules {
		g := slices.IndexFunc(groups, func(g slatewipe.Group) bool { return g.ID == r.Group })
		if g < 0 {
			return fmt.Errorf("rule %d: you are no longer in this group", i+1)
		}
		if r.PaidBy == "" {
			continue // the owner of the key
		}
		if err := (book.Target{Group: groups[g], PaidBy: r.PaidBy}).Check(); err != nil {
			return fmt.Errorf("rule %d: %w", i+1, err)
		}
	}
	return nil
}

func target(r config.Rule, groups []slatewipe.Group) string {
	for _, g := range groups {
		if g.ID != r.Group {
			continue
		}
		for _, m := range g.Members {
			if m.ID == r.PaidBy || r.PaidBy == "" && m.IsMe {
				return text.Clean(g.Name) + ", paid by " + text.Clean(m.Name)
			}
		}
		return text.Clean(g.Name) + ", paid by an unknown person"
	}
	return "unknown group"
}

// rule asks for one rule; the values in r are the suggestions.
func (s *Setup) rule(ctx context.Context, r config.Rule, folder string, senders []mailbox.Sender, groups []slatewipe.Group) (config.Rule, error) {
	if err := s.selection(ctx, &r, folder, senders); err != nil {
		return r, err
	}
	current := 0
	if r.Body {
		current = 1
	}
	s.Term.Printf("\n     Where is the invoice in these mails?\n")
	i, err := s.Term.Choose(ctx, "Invoice", []string{"Attached", "In the text of the mail, if nothing is attached"}, current)
	if err != nil {
		return r, err
	}
	r.Body = i == 1
	return r, s.group(ctx, &r, groups)
}

// selection shows who sent attachments lately, so that most people only type
// numbers.
func (s *Setup) selection(ctx context.Context, r *config.Rule, folder string, senders []mailbox.Sender) error {
	senders = senders[:min(len(senders), maxSenders)]
	if len(senders) > 0 {
		s.Term.Printf("\n     They sent you attachments lately (number of mails):\n")
	}
	for i, x := range senders {
		s.Term.Printf("     %2d) %s (%d)\n", i+1, text.Clean(x.Address), x.Mails)
	}
	s.Term.Printf(`
     Whose mails contain invoices for the same group? Type numbers, addresses or
     domains, like "1 3 example.com", or "all".
`)
	for {
		_, err := s.Term.Field(ctx, "Senders", preset(r.From, " ", "all"), func(v string) (err error) {
			r.From, err = parseSenders(v, senders)
			return err
		})
		if err != nil {
			return err
		}
		_, err = s.Term.Field(ctx, `Words in the subject, like "invoice, bill", or "any"`, preset(r.Subject, ", ", "any"), func(v string) error {
			r.Subject = nil
			if v == "any" {
				return nil
			}
			for w := range strings.SplitSeq(v, ",") {
				if w = strings.TrimSpace(w); w != "" {
					r.Subject = append(r.Subject, w)
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		if len(r.From)+len(r.Subject) > 0 || !strings.EqualFold(folder, "INBOX") {
			return nil
		}
		s.Term.Printf("     ! Your inbox also has private mails. Choose senders or words in the subject.\n")
	}
}

func preset(values []string, separator, none string) string {
	if len(values) == 0 {
		return none
	}
	return strings.Join(values, separator)
}

func parseSenders(s string, senders []mailbox.Sender) ([]string, error) {
	if s == "all" {
		return nil, nil
	}
	var from []string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == ',' }) {
		n, err := strconv.Atoi(f)
		switch {
		case err == nil && n >= 1 && n <= len(senders):
			f = senders[n-1].Address
		case err == nil || !strings.Contains(f, "."):
			return nil, fmt.Errorf("%q is not a number from the list, an address or a domain", f)
		}
		if !slices.Contains(from, f) {
			from = append(from, f)
		}
	}
	if len(from) == 0 {
		return nil, errors.New("choose at least one sender or type all")
	}
	return from, nil
}

func (s *Setup) group(ctx context.Context, r *config.Rule, groups []slatewipe.Group) error {
	names := make([]string, len(groups))
	for i, g := range groups {
		names[i] = text.Clean(g.Name) + " (" + text.Clean(g.Currency) + ")"
	}
	s.Term.Printf("\n     Which group gets these invoices?\n")
	current := slices.IndexFunc(groups, func(g slatewipe.Group) bool { return g.ID == r.Group })
	i, err := s.Term.Choose(ctx, "Group", names, current)
	if err != nil {
		return err
	}
	r.Group = groups[i].ID

	members := slices.DeleteFunc(slices.Clone(groups[i].Members), func(m slatewipe.Member) bool { return m.Left })
	names = make([]string, len(members))
	for i, m := range members {
		names[i] = text.Clean(m.Name)
	}
	current = slices.IndexFunc(members, func(m slatewipe.Member) bool { return m.ID == r.PaidBy })
	if current < 0 {
		current = slices.IndexFunc(members, func(m slatewipe.Member) bool { return m.IsMe })
	}
	s.Term.Printf("\n     Who pays them? They are split equally between all members.\n")
	if i, err = s.Term.Choose(ctx, "Paid by", names, current); err != nil {
		return err
	}
	r.PaidBy = members[i].ID
	return nil
}
