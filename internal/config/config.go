// Package config reads the settings file and fetches the secrets, which are
// never in that file.
package config

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/slatewipe/slatewipe-mail/internal/atomicfile"
	"github.com/slatewipe/slatewipe-mail/internal/mailbox"
)

// The environment variables for the secrets go before the commands.
const (
	PasswordEnv = "SLATEWIPE_MAIL_PASSWORD" //nolint:gosec // a name, not a password
	KeyEnv      = "SLATEWIPE_API_KEY"
)

type Config struct {
	Mail      Mail      `toml:"mail"`
	Slatewipe Slatewipe `toml:"slatewipe"`
	Rules     []Rule    `toml:"rules"`
}

// Rule selects mails and says where their invoices go. The first rule that
// fits a mail counts. See mailbox.Filter for From, Subject and Body.
type Rule struct {
	From    []string `toml:"from,omitempty"`
	Subject []string `toml:"subject,omitempty"`
	Body    bool     `toml:"body,omitempty"`
	// Attachment has patterns for the names of the invoices, see mailbox.Filter.
	Attachment []string `toml:"attachment,omitempty"`
	// Auto lets --auto book without asking, up to MaxAmount in the currency of
	// the group. The next invoice of a sender has to wait MinDays. VerifySender
	// is on if it is missing.
	Auto         bool   `toml:"auto,omitempty"`
	MaxAmount    string `toml:"max_amount,omitempty"`
	MinDays      *int   `toml:"min_days,omitempty"`
	VerifySender *bool  `toml:"verify_sender,omitempty"`

	Group  string `toml:"group"`   // ID, so that renaming the group changes nothing
	PaidBy string `toml:"paid_by"` // member ID; empty: the owner of the key
}

func (r Rule) String() string {
	var parts []string
	if len(r.From) > 0 {
		parts = append(parts, "from "+strings.Join(r.From, " or "))
	}
	if len(r.Subject) > 0 {
		parts = append(parts, "subject with "+strings.Join(r.Subject, " or "))
	}
	if r.all() {
		parts = append(parts, "all other mails")
	}
	if len(r.Attachment) > 0 {
		parts = append(parts, "attachment "+strings.Join(r.Attachment, " or "))
	}
	if r.Auto {
		parts = append(parts, "automatic up to "+r.MaxAmount)
		if !r.Verifies() {
			parts = append(parts, "sender not verified")
		}
	}
	return strings.Join(parts, ", ")
}

// defaultMinDays is less than a month, but more than the time until a reminder.
const defaultMinDays = 25

// Interval is the shortest time between two automatic bookings.
func (r Rule) Interval() time.Duration {
	days := defaultMinDays
	if r.MinDays != nil {
		days = *r.MinDays
	}
	return time.Duration(days) * 24 * time.Hour
}

// Series names what the rule selects. The interval counts per series: one
// sender, like PayPal, may send the receipts of several subscriptions.
func (r Rule) Series() string {
	return strings.ToLower(strings.Join(r.Subject, "\n") + "\n\n" + strings.Join(r.Attachment, "\n"))
}

// Verifies tells whether automatic bookings need a valid signature.
func (r Rule) Verifies() bool { return r.VerifySender == nil || *r.VerifySender }

// checkAuto keeps the risk small: a mail can say anything.
func (r Rule) checkAuto() error {
	switch {
	case !r.Auto && (r.MaxAmount != "" || r.MinDays != nil || r.VerifySender != nil):
		return errors.New("max_amount, min_days and verify_sender only work with auto = true")
	case !r.Auto:
		return nil
	case r.Body && !r.Verifies():
		return errors.New("auto with body = true needs a verified sender, remove verify_sender = false")
	case r.Body && len(r.Subject) == 0:
		return errors.New("auto with body = true needs a subject, like “Payment to Spotify”")
	case len(r.From) == 0 || slices.ContainsFunc(r.From, func(s string) bool { return strings.Index(s, "@") < 1 }):
		return errors.New("auto needs the full addresses of the senders in from, not only domains")
	case r.MaxAmount == "":
		return errors.New(`auto needs a limit, like max_amount = "120.00"`)
	case r.MinDays != nil && (*r.MinDays < 0 || *r.MinDays > 3650):
		return errors.New("min_days must be between 0 and 3650")
	}
	return nil
}

func (r Rule) all() bool { return len(r.From)+len(r.Subject) == 0 }

type Slatewipe struct {
	URL        string `toml:"url"`
	KeyCommand string `toml:"key_command,omitempty"`
}

// APIKey comes from the environment or from the output of key_command.
func (s Slatewipe) APIKey(ctx context.Context) (string, error) {
	return secret(ctx, KeyEnv, "slatewipe.key_command", s.KeyCommand)
}

type Mail struct {
	Server          string `toml:"server"` // host:port, TLS from the start (993)
	User            string `toml:"user"`
	Folder          string `toml:"folder"`
	PasswordCommand string `toml:"password_command,omitempty"`
}

// DefaultPath is ~/.config/slatewipe-mail/config.toml, also on the Mac.
func DefaultPath() (string, error) {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" && runtime.GOOS != "windows" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("find home directory: %w", err)
		}
		dir = filepath.Join(home, ".config")
	}
	if dir == "" {
		var err error
		if dir, err = os.UserConfigDir(); err != nil {
			return "", fmt.Errorf("find config directory: %w", err)
		}
	}
	return filepath.Join(dir, "slatewipe-mail", "config.toml"), nil
}

func Load(path string) (Config, error) {
	var c Config
	meta, err := toml.DecodeFile(path, &c)
	if err != nil {
		return Config{}, fmt.Errorf("read settings: %w", err)
	}
	// A typo must not silently fall back to a default.
	if unknown := meta.Undecoded(); len(unknown) > 0 {
		return Config{}, fmt.Errorf("%s: unknown setting %q", path, unknown[0])
	}
	c.fillDefaults()
	if err := cmp.Or(c.Mail.check(), c.CheckRules()); err != nil {
		return Config{}, fmt.Errorf("%s: %w (or run: slatewipe-mail init)", path, err)
	}
	return c, nil
}

// LoadForSetup accepts missing and incomplete settings, but not unreadable ones.
func LoadForSetup(path string) (c Config, exists bool, err error) {
	_, err = toml.DecodeFile(path, &c)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Config{}, true, fmt.Errorf("read the present settings: %w", err)
	}
	c.fillDefaults()
	return c, err == nil, nil
}

func (c *Config) fillDefaults() {
	if c.Mail.Folder == "" {
		c.Mail.Folder = "INBOX"
	}
	if c.Slatewipe.URL == "" {
		c.Slatewipe.URL = "https://slatewipe.app"
	}
}

// Save replaces the file as a whole; only the user can read it.
func Save(path string, c Config) error {
	var buf bytes.Buffer
	buf.WriteString("# Written by \"slatewipe-mail init\". Never put the password or the API key in here.\n\n")
	enc := toml.NewEncoder(&buf)
	enc.Indent = ""
	if err := enc.Encode(c); err != nil {
		return fmt.Errorf("save settings: %w", err)
	}
	if err := atomicfile.Write(path, buf.Bytes()); err != nil {
		return fmt.Errorf("save settings: %w", err)
	}
	return nil
}

func (m Mail) check() error {
	if host, port, err := net.SplitHostPort(m.Server); err != nil || host == "" || port == "" {
		return fmt.Errorf(`mail.server %q must look like "imap.example.com:993"`, m.Server)
	}
	if m.User == "" {
		return errors.New("mail.user is missing")
	}
	return nil
}

// CheckRules protects the inbox: without a selection, every private attachment
// there would go to the AI.
func (c Config) CheckRules() error {
	if len(c.Rules) == 0 {
		return errors.New("there are no rules that say which mails go to which group")
	}
	for i, r := range c.Rules {
		switch {
		case slices.ContainsFunc(slices.Concat(r.From, r.Subject, r.Attachment), func(s string) bool { return strings.TrimSpace(s) == "" }):
			return fmt.Errorf("rule %d: from, subject and attachment must not contain empty texts", i+1)
		case r.all() && strings.EqualFold(c.Mail.Folder, "INBOX"):
			return fmt.Errorf("rule %d: your inbox also has private mails, choose senders or words in the subject", i+1)
		case r.all() && i < len(c.Rules)-1:
			return fmt.Errorf("rule %d takes all mails, so it must be the last one", i+1)
		case r.Group == "":
			return fmt.Errorf("rule %d: the group is missing", i+1)
		}
		for _, p := range r.Attachment {
			if err := mailbox.CheckPattern(p); err != nil {
				return fmt.Errorf("rule %d: attachment %q is not a valid pattern", i+1, p)
			}
		}
		if err := r.checkAuto(); err != nil {
			return fmt.Errorf("rule %d: %w", i+1, err)
		}
	}
	return nil
}

// SortRules moves rules for all mails to the end.
func (c *Config) SortRules() {
	slices.SortStableFunc(c.Rules, func(a, b Rule) int {
		if a.all() == b.all() {
			return 0
		}
		if a.all() {
			return 1
		}
		return -1
	})
}

// Password comes from the environment or from the output of password_command.
func (m Mail) Password(ctx context.Context) (string, error) {
	return secret(ctx, PasswordEnv, "mail.password_command", m.PasswordCommand)
}

func secret(ctx context.Context, env, setting, command string) (string, error) {
	if v := os.Getenv(env); v != "" {
		return v, nil
	}
	if command == "" {
		return "", fmt.Errorf("set %s or the environment variable %s", setting, env)
	}
	shell, flag := "sh", "-c"
	if runtime.GOOS == "windows" {
		shell, flag = "cmd", "/C"
	}
	cmd := exec.CommandContext(ctx, shell, flag, command) //nolint:gosec // the user's own command
	cmd.Stdin, cmd.Stderr = os.Stdin, os.Stderr           // pass and others may ask for a passphrase
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("run %s: %w", setting, err)
	}
	// Like git and others: only the first line, pass keeps notes below it.
	line, _, _ := strings.Cut(string(out), "\n")
	if line = strings.TrimRight(line, "\r"); line == "" {
		return "", fmt.Errorf("%s printed nothing", setting)
	}
	return line, nil
}
