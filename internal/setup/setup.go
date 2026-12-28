// Package setup asks for the settings, tests them and saves them.
package setup

import (
	"context"
	"errors"
	"net"
	"net/http"
	"slices"
	"strings"

	"github.com/joern1811/slatewipe-mail/internal/config"
	"github.com/joern1811/slatewipe-mail/internal/slatewipe"
	"github.com/joern1811/slatewipe-mail/internal/terminal"
	"github.com/joern1811/slatewipe-mail/internal/text"
)

// Mailbox is what the setup needs from a signed-in mailbox.
type Mailbox interface {
	Find(folder string) (string, error)
	Close()
}

// API is what the setup needs from Slatewipe.
type API interface {
	Groups(ctx context.Context) ([]slatewipe.Group, error)
	ScanAllowed(ctx context.Context) (bool, error)
}

type Setup struct {
	Term   *terminal.Terminal
	SignIn func(ctx context.Context, server, user, password string) (Mailbox, error)
	API    func(url, key string) (API, error)
	// Keychain asks for a secret, stores it and returns the command that prints
	// it. Nil if this computer has no keychain we know.
	Keychain func(ctx context.Context, account string) (command string, err error)
}

// Run goes through all questions. The values in c are the suggestions, so
// running it again only needs Enter for what stays.
func (s *Setup) Run(ctx context.Context, c config.Config) (config.Config, error) {
	s.Term.Printf(`This tool reads invoices from one folder of your mailbox and changes nothing there.
The invoices you choose go to Slatewipe and to the AI provider you use there.
Everyone in the group can open the invoices you book. Ctrl-C ends the setup.
`)
	if err := s.mail(ctx, &c.Mail); err != nil {
		return c, err
	}
	return c, s.slatewipe(ctx, &c.Slatewipe)
}

func (s *Setup) mail(ctx context.Context, m *config.Mail) error {
	s.Term.Printf("\n1/2  Your mailbox\n")
	for failed := false; ; failed = true {
		if err := s.address(ctx, m); err != nil {
			return err
		}
		var err error
		m.PasswordCommand, err = s.secret(ctx, config.PasswordEnv, m.User, m.PasswordCommand, failed)
		if err != nil {
			return err
		}
		box, err := s.signIn(ctx, *m)
		if ctx.Err() != nil {
			return terminal.ErrQuit
		}
		if err != nil {
			s.problem(err)
			continue
		}
		defer box.Close()
		s.Term.Printf("     Signed in.\n")
		return s.folder(ctx, box, m)
	}
}

func (s *Setup) address(ctx context.Context, m *config.Mail) error {
	before := m.User
	_, err := s.Term.Field(ctx, "E-mail address or user name", m.User, func(v string) error {
		if v == "" {
			return errors.New("the address is missing")
		}
		if isMicrosoft(v) {
			return errors.New("Microsoft mailboxes only allow signing in through Microsoft, that does not work here") //nolint:staticcheck // a name
		}
		m.User = v
		return nil
	})
	if err != nil {
		return err
	}
	suggestion := m.Server
	if m.User != before || suggestion == "" {
		p := providerOf(m.User)
		suggestion = p.server
		if p.hint != "" {
			s.Term.Printf("     %s\n", p.hint)
		}
	}
	_, err = s.Term.Field(ctx, "IMAP server", suggestion, func(v string) error {
		if v == "" {
			return errors.New("the server is missing, look for “IMAP” in the help of your mail provider")
		}
		if _, _, splitErr := net.SplitHostPort(v); splitErr != nil {
			v = net.JoinHostPort(strings.Trim(v, "[]"), "993")
		}
		m.Server = v
		return nil
	})
	return err
}

func (s *Setup) signIn(ctx context.Context, m config.Mail) (Mailbox, error) {
	password, err := m.Password(ctx)
	if err != nil {
		return nil, err
	}
	return s.SignIn(ctx, m.Server, m.User, password)
}

func (s *Setup) folder(ctx context.Context, box Mailbox, m *config.Mail) error {
	found := ""
	_, err := s.Term.Field(ctx, "Folder with the invoices", m.Folder, func(v string) (err error) {
		if found, err = box.Find(v); err != nil {
			return errors.New(text.Line(err.Error()) + ". Create it in your mailbox or type another name")
		}
		return nil
	})
	m.Folder = found
	return err
}

func (s *Setup) slatewipe(ctx context.Context, c *config.Slatewipe) error {
	s.Term.Printf(`
2/2  Slatewipe
     In Slatewipe on the web, create an API key under Account. It needs the rights
     “Read and write” and “Scan receipts”.
`)
	for failed := false; ; failed = true {
		var err error
		c.KeyCommand, err = s.secret(ctx, config.KeyEnv, "api-key", c.KeyCommand, failed)
		if err != nil {
			return err
		}
		groups, err := s.connect(ctx, *c)
		if ctx.Err() != nil {
			return terminal.ErrQuit
		}
		if err != nil {
			s.problem(err)
			continue
		}
		return s.group(ctx, groups, c)
	}
}

// connect tests the key. It cannot test the right to write without booking.
func (s *Setup) connect(ctx context.Context, c config.Slatewipe) ([]slatewipe.Group, error) {
	key, err := c.APIKey(ctx)
	if err != nil {
		return nil, err
	}
	api, err := s.API(c.URL, key)
	if err != nil {
		return nil, err
	}
	groups, err := api.Groups(ctx)
	if err != nil {
		return nil, err
	}
	allowed, err := api.ScanAllowed(ctx)
	if e, ok := errors.AsType[*slatewipe.Error](err); ok && e.Status == http.StatusForbidden {
		return nil, errors.New("this key may not scan receipts, create one with the right “Scan receipts”")
	}
	if err != nil {
		return nil, err
	}
	s.Term.Printf("     Connected.\n")
	if !allowed {
		s.Term.Printf("     ! Before the first booking, allow the AI provider to read your receipts:\n       in Slatewipe under Account, “AI for receipts”.\n")
	}
	return groups, nil
}

func (s *Setup) group(ctx context.Context, groups []slatewipe.Group, c *config.Slatewipe) error {
	if len(groups) == 0 {
		return errors.New("you have no group yet, create one in Slatewipe and run this again")
	}
	names := make([]string, len(groups))
	for i, g := range groups {
		names[i] = text.Clean(g.Name) + " (" + text.Clean(g.Currency) + ")"
	}
	s.Term.Printf("\n     Which group gets the invoices?\n")
	current := slices.IndexFunc(groups, func(g slatewipe.Group) bool { return g.ID == c.Group })
	i, err := s.Term.Choose(ctx, "Group", names, current)
	if err != nil {
		return err
	}
	c.Group = groups[i].ID

	members := slices.DeleteFunc(slices.Clone(groups[i].Members), func(m slatewipe.Member) bool { return m.Left })
	names = make([]string, len(members))
	for i, m := range members {
		names[i] = text.Clean(m.Name)
	}
	current = slices.IndexFunc(members, func(m slatewipe.Member) bool { return m.ID == c.PaidBy })
	if current < 0 {
		current = slices.IndexFunc(members, func(m slatewipe.Member) bool { return m.IsMe })
	}
	s.Term.Printf("\n     Who pays the invoices? They are split equally between all members.\n")
	if i, err = s.Term.Choose(ctx, "Paid by", names, current); err != nil {
		return err
	}
	c.PaidBy = members[i].ID
	return nil
}

func (s *Setup) problem(err error) {
	s.Term.Printf("     ! %s\n     Please check your answers, Enter keeps a value.\n", text.Line(err.Error()))
}
