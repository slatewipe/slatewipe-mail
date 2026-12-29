package config

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestLoad(t *testing.T) {
	const valid = "[mail]\nserver = \"imap.example.com:993\"\nuser = \"anna@example.com\"\n"
	const rule = "[[rules]]\nfrom = [\"example.com\"]\ngroup = \"g\"\n"
	const auto = "[[rules]]\nfrom = [\"bill@example.com\"]\ngroup = \"g\"\nauto = true\n"
	tests := map[string]struct{ file, wantErr string }{
		"valid":            {valid + rule, ""},
		"no port":          {strings.Replace(valid, ":993", "", 1) + rule, "must look like"},
		"no user":          {strings.Replace(valid, "anna@example.com", "", 1) + rule, "mail.user is missing"},
		"unknown setting":  {valid + "pasword_command = \"x\"\n" + rule, "unknown setting"},
		"no rules":         {valid, "no rules"},
		"no group":         {valid + strings.Replace(rule, "group", "#", 1), "rule 1: the group is missing"},
		"empty text":       {valid + rule + "subject = [\" \"]\n", "empty texts"},
		"inbox, all mails": {valid + rule + strings.Replace(rule, "from", "#", 1), "rule 2: your inbox also has private mails"},
		"all mails last":   {valid + "folder = \"Bills\"\n" + rule + strings.Replace(rule, "from", "#", 1), ""},
		"all mails first":  {valid + "folder = \"Bills\"\n" + strings.Replace(rule, "from", "#", 1) + rule, "must be the last"},
		"not TOML":         {"[mail", "read settings"},
		"pattern":          {valid + rule + "attachment = [\"Rechnung*.pdf\"]\n", ""},
		"broken pattern":   {valid + rule + "attachment = [\"[a\"]\n", "not a valid pattern"},
		"empty pattern":    {valid + rule + "attachment = [\"\"]\n", "empty texts"},
		"auto":             {valid + auto + "max_amount = \"120.00\"\nmin_days = 0\n", ""},
		"auto, no limit":   {valid + auto, "auto needs a limit"},
		"auto, domain":     {valid + rule + "auto = true\nmax_amount = \"1.00\"\n", "full addresses"},
		"auto, @domain":    {valid + strings.Replace(auto, "bill@", "@", 1) + "max_amount = \"1.00\"\n", "full addresses"},
		"auto, no sender":  {valid + strings.Replace(auto, "from", "subject", 1) + "max_amount = \"1.00\"\n", "full addresses"},
		"auto, text":       {valid + auto + "max_amount = \"1.00\"\nbody = true\nsubject = [\"Payment to Spotify\"]\n", ""},
		"text, no subject": {valid + auto + "max_amount = \"1.00\"\nbody = true\n", "needs a subject"},
		"text, unverified": {valid + auto + "max_amount = \"1.00\"\nbody = true\nsubject = [\"x\"]\nverify_sender = false\n", "needs a verified sender"},
		"auto, days":       {valid + auto + "max_amount = \"1.00\"\nmin_days = -1\n", "min_days"},
		"limit, no auto":   {valid + rule + "max_amount = \"1.00\"\n", "only work with auto"},
		"verify, no auto":  {valid + rule + "verify_sender = false\n", "only work with auto"},
		"not verified":     {valid + auto + "max_amount = \"1.00\"\nverify_sender = false\n", ""},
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
			if !strings.Contains(tt.file, "folder") && c.Mail.Folder != "INBOX" {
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
		"nothing set":       {"", "", "", PasswordEnv},
	}
	if runtime.GOOS == "windows" { // cmd has no printf and keeps no spaces
		delete(tests, "spaces are kept")
		delete(tests, "empty output")
		tests["first line only"] = struct{ env, command, want, wantErr string }{"", "echo secret&echo note", "secret", ""}
		tests["command fails"] = struct{ env, command, want, wantErr string }{"", "echo secret& exit 1", "", "run mail.password_command"}
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Setenv(PasswordEnv, tt.env)
			got, err := Mail{PasswordCommand: tt.command}.Password(t.Context())
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("got error %v, want %q", err, tt.wantErr)
				}
				if strings.Contains(err.Error(), "secret") && strings.HasPrefix(tt.command, "echo secret") {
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

func TestSaveAndLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", "config.toml")
	c, exists, err := LoadForSetup(path)
	if err != nil || exists || c.Mail.Folder != "INBOX" {
		t.Fatalf("missing file: %+v, %v, %v", c, exists, err)
	}
	c.Mail.Server, c.Mail.User = "imap.example.com:993", "anna@example.com"
	c.Rules = []Rule{
		{From: []string{"example.com"}, Subject: []string{`"Rechnung"`, "bill"}, Group: "g", PaidBy: "m"},
		{From: []string{"hotel.example"}, Body: true, Group: "h"},
		{From: []string{"bill@power.example"}, Attachment: []string{"Bill*.pdf"}, Auto: true, MaxAmount: "120.00", MinDays: new(0), VerifySender: new(false), Group: "h"},
	}
	c.Mail.PasswordCommand = `printf '%s' "a\\b"`
	if err = Save(path, c); err != nil {
		t.Fatal(err)
	}
	if info, statErr := os.Stat(path); statErr != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, %v", info, statErr)
	}
	got, err := Load(path)
	if err != nil || !reflect.DeepEqual(got, c) {
		t.Errorf("got %+v, %v, want %+v", got, err, c)
	}
	if got, exists, err = LoadForSetup(path); err != nil || !exists || !reflect.DeepEqual(got, c) {
		t.Errorf("for setup: %+v, %v, %v", got, exists, err)
	}
	if err = os.WriteFile(path, []byte("[mail"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err = LoadForSetup(path); err == nil {
		t.Error("an unreadable file must not be replaced")
	}
}
