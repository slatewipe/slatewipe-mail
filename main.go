// Command slatewipe-mail books invoices from a mail folder in Slatewipe.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"github.com/joern1811/slatewipe-mail/internal/config"
	"github.com/joern1811/slatewipe-mail/internal/mailbox"
	"github.com/joern1811/slatewipe-mail/internal/text"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:], os.Stdout)
	stop()
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		// Errors may quote the mail server.
		fmt.Fprintln(os.Stderr, "slatewipe-mail:", text.Clean(err.Error()))
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("slatewipe-mail", flag.ContinueOnError)
	path := flags.String("config", "", "settings `file` (default ~/.config/slatewipe-mail/config.toml)")
	days := flags.Int("days", 90, "read mails of the last `n` days")
	dryRun := flags.Bool("dry-run", false, "only list the invoices, send nothing to Slatewipe")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unknown argument %q", flags.Arg(0))
	}
	if *days < 1 {
		return errors.New("--days must be at least 1")
	}
	if !*dryRun {
		return errors.New("booking is not built yet, use --dry-run")
	}
	if *path == "" {
		var err error
		if *path, err = config.DefaultPath(); err != nil {
			return err
		}
	}
	cfg, err := config.Load(*path)
	if err != nil {
		return err
	}
	password, err := cfg.Mail.Password(ctx)
	if err != nil {
		return err
	}
	folder, err := mailbox.Open(ctx, cfg.Mail.Server, cfg.Mail.User, password, cfg.Mail.Folder)
	if err != nil {
		return err
	}
	defer folder.Close()
	fmt.Fprintf(out, "Folder %q, mails of the last %d days\n\n", text.Clean(cfg.Mail.Folder), *days)
	return list(out, folder.Mails(time.Now().AddDate(0, 0, -*days)))
}
