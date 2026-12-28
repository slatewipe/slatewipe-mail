package state

import (
	"os"
	"path/filepath"
	"testing"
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
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("file mode %v, %v", info.Mode(), err)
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
