package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoad(t *testing.T) {
	const valid = "[mail]\nserver = \"imap.example.com:993\"\nuser = \"anna@example.com\"\n"
	tests := map[string]struct{ file, wantErr string }{
		"valid":           {valid, ""},
		"no port":         {strings.Replace(valid, ":993", "", 1), "must look like"},
		"no user":         {strings.Replace(valid, "anna@example.com", "", 1), "mail.user is missing"},
		"unknown setting": {valid + "pasword_command = \"x\"\n", "unknown setting"},
		"not TOML":        {"[mail", "read settings"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte(tt.file), 0o600); err != nil {
				t.Fatal(err)
			}
			c, err := Load(path)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("got error %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if c.Mail.Folder != "Slatewipe" {
				t.Errorf("folder = %q, want the default", c.Mail.Folder)
			}
		})
	}
}

func TestPassword(t *testing.T) {
	tests := map[string]struct{ env, command, want, wantErr string }{
		"environment first": {"from-env", "echo from-command", "from-env", ""},
		"first line only":   {"", "printf 'secret\\nnote\\n'", "secret", ""},
		"spaces are kept":   {"", "printf 'abcd efgh '", "abcd efgh ", ""},
		"empty output":      {"", "true", "", "printed nothing"},
		"command fails":     {"", "echo secret; exit 1", "", "run mail.password_command"},
		"nothing set":       {"", "", "", passwordEnv},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Setenv(passwordEnv, tt.env)
			got, err := Mail{PasswordCommand: tt.command}.Password(t.Context())
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("got error %v, want %q", err, tt.wantErr)
				}
				if strings.Contains(err.Error(), "secret") && tt.command == "echo secret; exit 1" {
					t.Errorf("error shows the output of the command: %v", err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("got %q, %v, want %q", got, err, tt.want)
			}
		})
	}
}
