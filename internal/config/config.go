// Package config reads the settings file and fetches the secrets, which are
// never in that file.
package config

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/BurntSushi/toml"
)

const passwordEnv = "SLATEWIPE_MAIL_PASSWORD" //nolint:gosec // a name, not a password

type Config struct {
	Mail Mail `toml:"mail"`
}

type Mail struct {
	Server          string `toml:"server"` // host:port, TLS from the start (993)
	User            string `toml:"user"`
	Folder          string `toml:"folder"`
	PasswordCommand string `toml:"password_command"`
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
	if c.Mail.Folder == "" {
		c.Mail.Folder = "Slatewipe"
	}
	if err := c.Mail.check(); err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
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

// Password comes from the environment or from the output of password_command.
func (m Mail) Password(ctx context.Context) (string, error) {
	return secret(ctx, passwordEnv, "mail.password_command", m.PasswordCommand)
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
