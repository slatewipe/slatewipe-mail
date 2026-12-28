package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"

	"github.com/joern1811/slatewipe-mail/internal/config"
	"github.com/joern1811/slatewipe-mail/internal/mailbox"
	"github.com/joern1811/slatewipe-mail/internal/setup"
	"github.com/joern1811/slatewipe-mail/internal/slatewipe"
	"github.com/joern1811/slatewipe-mail/internal/terminal"
)

// initialize asks for the settings, tests both accounts and saves the file.
func initialize(ctx context.Context, args []string, in *os.File, out io.Writer) error {
	flags := flag.NewFlagSet("slatewipe-mail init", flag.ContinueOnError)
	path := flags.String("config", "", configUsage)
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unknown argument %q", flags.Arg(0))
	}
	if !isTerminal(in) {
		return errors.New("init asks questions and needs a terminal")
	}
	if *path == "" {
		var err error
		if *path, err = config.DefaultPath(); err != nil {
			return err
		}
	}
	present, exists, err := config.LoadForSetup(*path)
	if err != nil {
		return err
	}
	if exists {
		fmt.Fprintf(out, "Changing the settings in %s. Your own comments there get lost.\n\n", *path)
	}

	s := setup.Setup{
		Term: terminal.New(in, out),
		SignIn: func(ctx context.Context, server, user, password string) (setup.Mailbox, error) {
			return mailbox.SignIn(ctx, server, user, password)
		},
		API: func(url, key string) (setup.API, error) { return slatewipe.New(url, key) },
	}
	if runtime.GOOS == "darwin" {
		s.Keychain = setup.MacKeychain
	}
	cfg, err := s.Run(ctx, present)
	if errors.Is(err, terminal.ErrQuit) {
		fmt.Fprintln(out, "The settings were not saved.")
		return nil
	}
	if err != nil {
		return err
	}
	if err := config.Save(*path, cfg); err != nil {
		return err
	}
	fmt.Fprintf(out, "\nSaved in %s.\nNext, list your invoices without sending anything: slatewipe-mail --dry-run\n", *path)
	return nil
}

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
