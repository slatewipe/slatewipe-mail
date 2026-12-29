// Command slatewipe-mail books invoices from a mail folder in Slatewipe.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"os"
	"os/signal"
	"runtime/debug"
	"slices"
	"time"

	"github.com/slatewipe/slatewipe-mail/internal/book"
	"github.com/slatewipe/slatewipe-mail/internal/config"
	"github.com/slatewipe/slatewipe-mail/internal/mailbox"
	"github.com/slatewipe/slatewipe-mail/internal/slatewipe"
	"github.com/slatewipe/slatewipe-mail/internal/state"
	"github.com/slatewipe/slatewipe-mail/internal/terminal"
	"github.com/slatewipe/slatewipe-mail/internal/text"
)

// version is set when a release is built.
var version string

func currentVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok { // installed with "go install"
		return info.Main.Version
	}
	return "unknown"
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:], os.Stdin, os.Stdout)
	stop()
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		// Errors may quote the mail server.
		fmt.Fprintln(os.Stderr, "slatewipe-mail:", text.Line(err.Error()))
		os.Exit(1)
	}
}

const configUsage = "settings `file` (default ~/.config/slatewipe-mail/config.toml)"

func run(ctx context.Context, args []string, in *os.File, out io.Writer) error {
	if len(args) > 0 && args[0] == "init" {
		return initialize(ctx, args[1:], in, out)
	}
	if len(args) == 1 && (args[0] == "version" || args[0] == "--version") {
		fmt.Fprintln(out, "slatewipe-mail", currentVersion())
		return nil
	}
	flags := flag.NewFlagSet("slatewipe-mail", flag.ContinueOnError)
	path := flags.String("config", "", configUsage)
	flags.Usage = func() {
		_, _ = io.WriteString(flags.Output(), "slatewipe-mail init   ask for the settings\nslatewipe-mail        book the invoices, asks about each one\nslatewipe-mail --auto book what the rules allow, for cron jobs\nslatewipe-mail version\n\n")
		flags.PrintDefaults()
	}
	days := flags.Int("days", 90, "read mails of the last `n` days")
	limit := flags.Int("max", 10, "read at most `n` invoices")
	dryRun := flags.Bool("dry-run", false, "only list the invoices, send nothing to Slatewipe")
	auto := flags.Bool("auto", false, "ask nothing: book what rules with auto = true allow, list the rest")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unknown argument %q", flags.Arg(0))
	}
	if *days < 1 {
		return errors.New("--days must be at least 1")
	}
	if *limit < 1 {
		return errors.New("--max must be at least 1")
	}
	if !*dryRun && !*auto && !isTerminal(in) {
		return errors.New("booking asks about every invoice and needs a terminal, use --auto or --dry-run without one")
	}
	if *path == "" {
		var err error
		if *path, err = config.DefaultPath(); err != nil {
			return err
		}
	}
	cfg, err := config.Load(*path)
	if errors.Is(err, fs.ErrNotExist) {
		return errors.New("there are no settings yet, start with: slatewipe-mail init")
	}
	if err != nil {
		return err
	}
	// Before the mailbox, so that wrong settings show up early.
	b, err := booker(ctx, cfg, *dryRun)
	if err != nil {
		return err
	}
	b.Term = terminal.New(in, out)
	password, err := cfg.Mail.Password(ctx)
	if err != nil {
		return err
	}
	box, err := mailbox.SignIn(ctx, cfg.Mail.Server, cfg.Mail.User, password)
	if err != nil {
		return err
	}
	defer box.Close()
	folder, err := box.Open(cfg.Mail.Folder)
	if err != nil {
		return err
	}
	quiet := *auto && !*dryRun // a cron job sends every output as a mail
	if !quiet {
		fmt.Fprintf(out, "Folder %q, last %d days\n", text.Clean(cfg.Mail.Folder), *days)
	}
	filters := make([]mailbox.Filter, len(cfg.Rules))
	for i, r := range cfg.Rules {
		if !quiet {
			fmt.Fprintf(out, "  Rule %d: %s\n", i+1, text.Line(r.String()))
		}
		filters[i] = mailbox.Filter{From: r.From, Subject: r.Subject, Body: r.Body, Attachment: r.Attachment, Origin: *auto && r.Auto && r.Verifies()}
	}
	mails := folder.Mails(time.Now().AddDate(0, 0, -*days), filters)
	switch {
	case *auto:
		return b.RunAuto(ctx, mails, *limit, *dryRun)
	case *dryRun:
		return list(out, mails)
	}
	return bookAll(ctx, b, mails, *limit)
}

// booker checks the settings for Slatewipe and loads the groups. A dry run does
// not contact Slatewipe.
func booker(ctx context.Context, cfg config.Config, dryRun bool) (*book.Booker, error) {
	path, err := state.DefaultPath()
	if err != nil {
		return nil, err
	}
	done, err := state.Open(path)
	if err != nil {
		return nil, err
	}
	b := &book.Booker{Done: done}
	if dryRun {
		for _, r := range cfg.Rules {
			b.Targets = append(b.Targets, book.Target{Group: slatewipe.Group{ID: r.Group}, PaidBy: r.PaidBy, Auto: automatic(r), Series: r.Series()})
		}
		return b, nil
	}
	key, err := cfg.Slatewipe.APIKey(ctx)
	if err != nil {
		return nil, err
	}
	api, err := slatewipe.New(cfg.Slatewipe.URL, key)
	if err != nil {
		return nil, err
	}
	b.API = api
	groups := map[string]slatewipe.Group{}
	for i, r := range cfg.Rules {
		g, ok := groups[r.Group]
		if !ok {
			if g, err = api.Group(ctx, r.Group); err != nil {
				return nil, fmt.Errorf("rule %d: load the group: %w", i+1, err)
			}
			groups[r.Group] = g
		}
		t := book.Target{Group: g, PaidBy: r.PaidBy, Auto: automatic(r), Series: r.Series()}
		for _, m := range g.Members {
			if m.IsMe && t.PaidBy == "" {
				t.PaidBy = m.ID
			}
		}
		if err := t.Check(); err != nil {
			return nil, fmt.Errorf("rule %d: %w", i+1, err)
		}
		if t.Auto != nil {
			if err := t.Auto.SetLimit(g.Currency); err != nil {
				return nil, fmt.Errorf("rule %d: %w", i+1, err)
			}
		}
		b.Targets = append(b.Targets, t)
	}
	return b, nil
}

func automatic(r config.Rule) *book.Auto {
	if !r.Auto {
		return nil
	}
	return &book.Auto{Limit: r.MaxAmount, Interval: r.Interval(), Trust: !r.Verifies()}
}

// bookAll first collects the new invoices, so that the user knows how many
// scans are ahead, and then goes through them.
func bookAll(ctx context.Context, b *book.Booker, mails iter.Seq2[mailbox.Mail, error], limit int) error {
	var open []mailbox.Mail
	seen := map[string]bool{}
	invoices, unreadable := 0, 0
	for m, err := range mails {
		if err != nil {
			unreadable++
			b.Term.Printf("!  %s\n", text.Clean(err.Error()))
			continue
		}
		m = b.New(m)
		m.Invoices = slices.DeleteFunc(m.Invoices, func(a mailbox.Attachment) bool { return seen[a.Key()] })
		if len(m.Invoices) == 0 {
			continue
		}
		if invoices > 0 && invoices+len(m.Invoices) > limit {
			b.Term.Printf("There are more than %d new invoices, the rest comes next time (--max).\n", limit)
			break
		}
		for _, a := range m.Invoices {
			seen[a.Key()] = true
		}
		invoices += len(m.Invoices)
		open = append(open, m)
	}
	if invoices == 0 {
		b.Term.Printf("No new invoices.\n")
	} else {
		b.Term.Printf("%s, up to %s to read\n", count(invoices, "new invoice"), count(invoices, "scan"))
	}
	if err := b.Run(ctx, open); err != nil {
		return err
	}
	if unreadable > 0 {
		return fmt.Errorf("%s could not be read", count(unreadable, "mail"))
	}
	return nil
}
