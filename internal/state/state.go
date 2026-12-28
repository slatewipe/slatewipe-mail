// Package state remembers which invoices are finished.
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
)

type Stage string

const (
	New     Stage = ""
	Booked  Stage = "booked" // the expense exists, its receipt may be missing
	Done    Stage = "done"
	Skipped Stage = "skipped"
)

// Store keeps the stage of each invoice, by the key of its content. It holds
// no names or amounts.
type Store struct {
	path   string
	stages map[string]Stage
}

// DefaultPath is ~/.local/state/slatewipe-mail/done.json, also on the Mac.
func DefaultPath() (string, error) {
	dir := os.Getenv("XDG_STATE_HOME")
	if dir == "" {
		var err error
		if runtime.GOOS == "windows" {
			dir, err = os.UserConfigDir()
		} else if dir, err = os.UserHomeDir(); err == nil {
			dir = filepath.Join(dir, ".local", "state")
		}
		if err != nil {
			return "", fmt.Errorf("find state directory: %w", err)
		}
	}
	return filepath.Join(dir, "slatewipe-mail", "done.json"), nil
}

// Open loads the list. A missing file is an empty list. A damaged one is an
// error: starting over would offer every invoice again.
func Open(path string) (*Store, error) {
	s := &Store{path: path, stages: map[string]Stage{}}
	data, err := os.ReadFile(path) //nolint:gosec // the user's own file
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read finished invoices: %w", err)
	}
	if err := json.Unmarshal(data, &s.stages); err != nil || s.stages == nil {
		return nil, fmt.Errorf("the list of finished invoices is damaged, repair or remove %s", path)
	}
	return s, nil
}

func (s *Store) Stage(key string) Stage { return s.stages[key] }

// Set saves the stage before it returns. The file is replaced as a whole, so
// an interruption cannot damage it.
func (s *Store) Set(key string, stage Stage) error {
	s.stages[key] = stage
	if err := s.save(); err != nil {
		return fmt.Errorf("save finished invoices: %w", err)
	}
	return nil
}

func (s *Store) save() error {
	data, err := json.MarshalIndent(s.stages, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".done-*") // readable only by the user
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(data)
	if err = errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path)
}
