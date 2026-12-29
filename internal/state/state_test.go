package state

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", "done.json")
	s, err := Open(path)
	if err != nil || s.Stage("a") != New {
		t.Fatalf("missing file: %v", err)
	}
	for key, stage := range map[string]Stage{"a": Booked, "b": Skipped} {
		if err = s.Set(key, stage); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.Set("a", Done); err != nil {
		t.Fatal(err)
	}
	again, err := Open(path)
	if err != nil || again.Stage("a") != Done || again.Stage("b") != Skipped {
		t.Errorf("after loading: %v, %v", again, err)
	}
	if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("file mode %v, %v", info, err)
	}
}

func TestOpenDamaged(t *testing.T) {
	for _, content := range []string{"", "null", "{", "[]"} {
		path := filepath.Join(t.TempDir(), "done.json")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(path); err == nil {
			t.Errorf("%q was accepted", content)
		}
	}
}

func TestHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "done.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	other, err := Open(path) // a job in the background
	if err != nil {
		t.Fatal(err)
	}
	mail, days := time.Date(2026, 12, 20, 23, 0, 0, 0, time.UTC), 24*time.Hour
	if err = other.AddBooking("Bill@Power.example", "g", mail); err != nil {
		t.Fatal(err)
	}
	if err = other.Set("theirs", Done); err != nil {
		t.Fatal(err)
	}
	if err = s.Set("ours", Done); err != nil { // must keep both
		t.Fatal(err)
	}
	if s, err = Open(path); err != nil || s.Stage("theirs") != Done || s.Stage("ours") != Done {
		t.Fatalf("lost an entry: %+v, %v", s, err)
	}
	for name, tt := range map[string]struct {
		sender, group string
		date          time.Time
		days          int
		want          bool
	}{
		"same day":       {"bill@power.example", "g", mail, 25, true},
		"24 days later":  {"bill@power.example", "g", mail.AddDate(0, 0, 24), 25, true},
		"25 days later":  {"bill@power.example", "g", mail.AddDate(0, 0, 25), 25, false},
		"24 days before": {"bill@power.example", "g", mail.AddDate(0, 0, -24), 25, true},
		"turned off":     {"bill@power.example", "g", mail, 0, false},
		"other sender":   {"x@power.example", "g", mail, 25, false},
		"other group":    {"bill@power.example", "h", mail, 25, false},
	} {
		if got := s.BookedWithin(tt.sender, tt.group, tt.date, time.Duration(tt.days)*days); got != tt.want {
			t.Errorf("%s: got %v", name, got)
		}
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(path), "history.json"))
	if err != nil || strings.Contains(string(data), "power") {
		t.Errorf("the file shows the sender: %s, %v", data, err)
	}
}
