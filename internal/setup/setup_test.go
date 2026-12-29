package setup

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/slatewipe/slatewipe-mail/internal/config"
	"github.com/slatewipe/slatewipe-mail/internal/mailbox"
	"github.com/slatewipe/slatewipe-mail/internal/slatewipe"
	"github.com/slatewipe/slatewipe-mail/internal/terminal"
)

type fakeBox struct{}

func (fakeBox) Close() {}

func (fakeBox) Find(name string) (string, error) {
	if name == "Slatewipe" {
		return "INBOX.Slatewipe", nil
	}
	if name == "INBOX.Slatewipe" {
		return name, nil
	}
	return "", errors.New("there is no folder")
}

func (fakeBox) Senders(string, time.Time) ([]mailbox.Sender, error) {
	return []mailbox.Sender{{Address: "bill@power.example", Mails: 3}, {Address: "shop@example.com", Mails: 1}}, nil
}

type fakeAPI struct {
	groups  []slatewipe.Group
	allowed bool
	scanErr error
}

func (f fakeAPI) Groups(context.Context) ([]slatewipe.Group, error) { return f.groups, nil }
func (f fakeAPI) ScanAllowed(context.Context) (bool, error)         { return f.allowed, f.scanErr }

var groups = []slatewipe.Group{
	{ID: "g1", Name: "Weekend", Currency: "EUR", Members: []slatewipe.Member{{ID: "w", Name: "Anna", IsMe: true}}},
	{ID: "g2", Name: "Flat share", Currency: "EUR", Members: []slatewipe.Member{
		{ID: "x", Name: "Old", Left: true}, {ID: "b", Name: "Ben"}, {ID: "a", Name: "Anna", IsMe: true},
	}},
}

// newSetup accepts the password "right" and the key "slw_right".
func newSetup(api fakeAPI, answers string) (*Setup, *strings.Builder) {
	var out strings.Builder
	return &Setup{
		Term: terminal.New(strings.NewReader(answers), &out),
		SignIn: func(_ context.Context, _, _, password string) (Mailbox, error) {
			if password != "right" {
				return nil, errors.New("wrong password")
			}
			return fakeBox{}, nil
		},
		API: func(_, key string) (API, error) {
			if key != "slw_right" {
				return nil, errors.New("wrong key")
			}
			return api, nil
		},
	}, &out
}

func TestRun(t *testing.T) {
	empty := config.Config{Mail: config.Mail{Folder: "Slatewipe"}, Slatewipe: config.Slatewipe{URL: "https://slatewipe.app"}}
	full := config.Config{
		Mail:      config.Mail{Server: "imap.gmail.com:993", User: "anna@gmail.com", Folder: "INBOX.Slatewipe", PasswordCommand: "echo right"},
		Slatewipe: config.Slatewipe{URL: "https://slatewipe.app", KeyCommand: "echo slw_right"},
		Rules:     []config.Rule{{Group: "g2", PaidBy: "a"}},
	}
	ben := full
	ben.Rules = []config.Rule{{Group: "g2", PaidBy: "b"}}
	ok := fakeAPI{groups: groups, allowed: true}
	tests := map[string]struct {
		api     fakeAPI
		start   config.Config
		answers string
		want    config.Config // empty: error
		output  string
	}{
		"first time":          {ok, empty, "anna@gmail.com\n\necho right\n\necho slw_right\n\n\n\n2\n\n\n", full, "app password"},
		"again, only Enter":   {ok, full, "\n\n\n\n\n\n", full, "[echo right]"},
		"someone else pays":   {ok, full, "\n\n\n\n\nc\n\n\n\n\n1\n\n", ben, "1) Ben"},
		"wrong password":      {ok, full, "\n\necho wrong\n\n\necho right\n\n\n\n", full, "wrong password"},
		"command fails":       {ok, full, "\n\nfalse\n\n\necho right\n\n\n\n", full, "run mail.password_command"},
		"wrong key":           {ok, full, "\n\n\n\necho no\necho slw_right\n\n", full, "wrong key"},
		"wrong folder":        {ok, full, "\n\n\nNope\nSlatewipe\n\n\n", full, "no folder"},
		"wrong group":         {ok, full, "\n\n\n\n\nc\n\n\n\n3\nx\n0\n2\n\n\n", full, "from 1 to 2"},
		"Microsoft":           {ok, empty, "anna@outlook.com\nanna@gmail.com\n\necho right\n\necho slw_right\n\n\n\n2\n\n\n", full, "only allow signing in"},
		"server without port": {ok, full, "\nimap.gmail.com\n\n\n\n\n", full, ""},
		"no consent yet":      {fakeAPI{groups: groups}, full, "\n\n\n\n\n\n", full, "allow the AI provider"},
		"no right to scan":    {fakeAPI{groups: groups, scanErr: &slatewipe.Error{Status: 403}}, full, "\n\n\n\n\n", config.Config{}, "may not scan"},
		"no group":            {fakeAPI{allowed: true}, full, "\n\n\n\n\n", config.Config{}, ""},
		"quit":                {ok, full, "\n\n", config.Config{}, ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			s, out := newSetup(tt.api, tt.answers)
			got, err := s.Run(t.Context(), tt.start)
			if tt.want.Mail.User == "" {
				if err == nil {
					t.Error("want an error")
				}
			} else if err != nil || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v, %v\nwant %+v\n%s", got, err, tt.want, out)
			}
			if !strings.Contains(out.String(), tt.output) {
				t.Errorf("output misses %q:\n%s", tt.output, out)
			}
			if strings.Contains(out.String(), "slw_right\n") {
				t.Error("the key must not be printed")
			}
		})
	}
}

func TestSecret(t *testing.T) {
	tests := map[string]struct {
		answers, current string
		failed           bool
		want             string
	}{
		"keychain first":       {"\n", "", false, "from keychain"},
		"command":              {"2\npass show x\n", "", false, "pass show x"},
		"keep":                 {"\n", "old", false, "old"},
		"not after a failure":  {"\n", "old", true, "from keychain"},
		"keep after a failure": {"3\n", "old", true, "old"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			s := &Setup{
				Term:     terminal.New(strings.NewReader(tt.answers), io.Discard),
				Keychain: func(context.Context, string) (string, error) { return "from keychain", nil },
			}
			if got, err := s.secret(t.Context(), config.KeyEnv, "api-key", tt.current, tt.failed); err != nil || got != tt.want {
				t.Errorf("got %q, %v, want %q", got, err, tt.want)
			}
		})
	}
	t.Run("environment", func(t *testing.T) {
		t.Setenv(config.KeyEnv, "slw_x")
		s := &Setup{Term: terminal.New(strings.NewReader(""), io.Discard)}
		if got, err := s.secret(t.Context(), config.KeyEnv, "api-key", "", false); err != nil || got != "" {
			t.Errorf("got %q, %v", got, err)
		}
		if _, err := s.secret(t.Context(), config.KeyEnv, "api-key", "", true); err == nil {
			t.Error("a wrong variable must end the setup, asking again cannot help")
		}
	})
}

func TestProviderOf(t *testing.T) {
	for user, want := range map[string]string{
		"Anna@GMAIL.com": "imap.gmail.com:993", "a@gmx.de": "imap.gmx.net:993", "a@web.de": "imap.web.de:993",
		"a@example.org": "imap.example.org:993", "anna": "", "a@": "",
	} {
		if got := providerOf(user).server; got != want {
			t.Errorf("providerOf(%q) = %q, want %q", user, got, want)
		}
	}
	for user, want := range map[string]bool{"a@outlook.com": true, "a@hotmail.de": true, "a@live.example.org": false, "outlook": false} {
		if isMicrosoft(user) != want {
			t.Errorf("isMicrosoft(%q) = %v", user, !want)
		}
	}
}

func TestQuote(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("only for the keychain of macOS")
	}
	for _, s := range []string{"anna@example.com", "o'neil", "$(false) `x` \"y\" \\"} {
		out, err := exec.CommandContext(t.Context(), "sh", "-c", "printf %s "+quote(s)).Output() //nolint:gosec // the point of the test
		if err != nil || string(out) != s {
			t.Errorf("quote(%q) arrives as %q, %v", s, out, err)
		}
	}
}

func TestSelection(t *testing.T) {
	none := config.Rule{}
	set := config.Rule{From: []string{"old.example"}, Subject: []string{"bill", "Rechnung"}}
	tests := map[string]struct {
		start         config.Rule
		answers       string
		from, subject []string
		output        string
	}{
		"numbers and domains":   {none, "2, 1 other.example 2\n\n", []string{"shop@example.com", "bill@power.example", "other.example"}, nil, "1) bill@power.example (3)"},
		"keep":                  {set, "\n\n", set.From, set.Subject, "[bill, Rechnung]"},
		"remove one":            {set, "all\n\n", nil, set.Subject, ""},
		"only the subject":      {none, "all\n invoice , your bill,\n", nil, []string{"invoice", "your bill"}, ""},
		"inbox needs one":       {none, "\n\n1\n\n", []string{"bill@power.example"}, nil, "private mails"},
		"own folder needs none": {none, "\n\n", nil, nil, ""},
		"wrong answers":         {none, "3\n0\nshop\n,\n1\n\n", []string{"bill@power.example"}, nil, "not a number"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			s, out := newSetup(fakeAPI{}, tt.answers)
			r := tt.start
			folder := "INBOX"
			if name == "own folder needs none" {
				folder = "Bills"
			}
			senders, _ := fakeBox{}.Senders("", time.Time{})
			if err := s.selection(t.Context(), &r, folder, senders); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(r.From, tt.from) || !slices.Equal(r.Subject, tt.subject) || !strings.Contains(out.String(), tt.output) {
				t.Errorf("from %q, subject %q\n%s", r.From, r.Subject, out)
			}
		})
	}
}

func TestRules(t *testing.T) {
	power := config.Rule{From: []string{"power.example"}, Group: "g2", PaidBy: "a"}
	hotel := config.Rule{From: []string{"hotel.example"}, Group: "g1", PaidBy: "w"}
	rest := config.Rule{Group: "g1", PaidBy: "w"}
	gone := config.Rule{From: []string{"x.example"}, Group: "old", PaidBy: "a"}
	left := config.Rule{From: []string{"power.example"}, Group: "g2", PaidBy: "x"}
	tests := map[string]struct {
		start   []config.Rule
		answers string
		want    []config.Rule
		output  string
	}{
		"first and second":     {nil, "power.example\n\n\n2\n\na\nhotel.example\n\n\n1\n\n\n", []config.Rule{power, hotel}, "→ Weekend, paid by Anna"},
		"keep":                 {[]config.Rule{power, hotel}, "\n", []config.Rule{power, hotel}, "1) from power.example\n"},
		"remove":               {[]config.Rule{power, hotel}, "r\n3\n1\n\n", []config.Rule{hotel}, "from 1 to 2"},
		"change":               {[]config.Rule{power, power}, "c\n2\nhotel.example\n\n\n1\n\n\n", []config.Rule{power, hotel}, ""},
		"remove the last":      {[]config.Rule{power}, "r\nhotel.example\n\n\n1\n\n\n", []config.Rule{hotel}, ""},
		"all mails to the end": {[]config.Rule{rest}, "a\npower.example\n\n\n2\n\n\n", []config.Rule{power, rest}, "all other mails"},
		"in the text":          {[]config.Rule{power}, "c\n\n\n2\n\n\n\n", []config.Rule{{From: power.From, Body: true, Group: "g2", PaidBy: "a"}}, "In the text of the mail"},
		"group is gone":        {[]config.Rule{power, gone}, "\nr\n2\n\n", []config.Rule{power}, "no longer in this group"},
		"payer has left":       {[]config.Rule{left}, "\nc\n\n\n\n\n\n\n", []config.Rule{power}, "has left"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			s, out := newSetup(fakeAPI{}, tt.answers)
			c := config.Config{Mail: config.Mail{Folder: "Bills"}, Rules: tt.start}
			if err := s.rules(t.Context(), &c, nil, groups); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if !reflect.DeepEqual(c.Rules, tt.want) || !strings.Contains(out.String(), tt.output) {
				t.Errorf("got %+v\n%s", c.Rules, out)
			}
		})
	}
}
