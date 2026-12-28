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

	"github.com/BurntSushi/toml"

	"github.com/slatewipe/slatewipe-mail/internal/atomicfile"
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
	Group   string   `toml:"group"`   // ID, so that renaming the group changes nothing
	PaidBy  string   `toml:"paid_by"` // member ID; empty: the owner of the key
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
		return "all other mails"
	}
	return strings.Join(parts, ", ")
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
		case slices.ContainsFunc(slices.Concat(r.From, r.Subject), func(s string) bool { return strings.TrimSpace(s) == "" }):
			return fmt.Errorf("rule %d: from and subject must not contain empty texts", i+1)
		case r.all() && strings.EqualFold(c.Mail.Folder, "INBOX"):
			return fmt.Errorf("rule %d: your inbox also has private mails, choose senders or words in the subject", i+1)
		case r.all() && i < len(c.Rules)-1:
			return fmt.Errorf("rule %d takes all mails, so it must be the last one", i+1)
		case r.Group == "":
			return fmt.Errorf("rule %d: the group is missing", i+1)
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
