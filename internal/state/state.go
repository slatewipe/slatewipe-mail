// Package state remembers which invoices are finished.
package state

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/slatewipe/slatewipe-mail/internal/atomicfile"
)

type Stage string

const (
	New     Stage = ""
	Booked  Stage = "booked" // the expense exists, its receipt may be missing
	Done    Stage = "done"
	Skipped Stage = "skipped"
	Waiting Stage = "waiting" // read by --auto, but the user has to look at it
)

// Store keeps the stage of each invoice, by the key of its content, and the
// days of the bookings per sender. It holds no names or amounts.
type Store struct {
	path    string
	stages  map[string]Stage
	history map[string][]string // hash of sender and series → dates of the booked mails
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
	s := &Store{path: path}
	return s, s.load()
}

// load also runs before each change: a job in the background may have written
// while this program waited for an answer.
func (s *Store) load() error {
	var err error
	if s.stages, err = read[Stage](s.path); err != nil {
		return err
	}
	s.history, err = read[[]string](s.historyPath())
	return err
}

func (s *Store) historyPath() string { return filepath.Join(filepath.Dir(s.path), "history.json") }

func read[T any](path string) (map[string]T, error) {
	values := map[string]T{}
	data, err := os.ReadFile(path) //nolint:gosec // the user's own file
	if errors.Is(err, fs.ErrNotExist) {
		return values, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read finished invoices: %w", err)
	}
	if err := json.Unmarshal(data, &values); err != nil || values == nil {
		return nil, fmt.Errorf("the list of finished invoices is damaged, repair or remove %s", path)
	}
	return values, nil
}

func (s *Store) Stage(key string) Stage { return s.stages[key] }

// Set saves the stage before it returns. The file is replaced as a whole, so
// an interruption cannot damage it.
func (s *Store) Set(key string, stage Stage) error {
	if err := s.load(); err != nil {
		return err
	}
	s.stages[key] = stage
	return save(s.path, s.stages)
}

// AddBooking remembers the date of a mail whose invoice was booked, or waits
// for the user to decide: either way a second invoice of the series that
// follows shortly is about the same money.
func (s *Store) AddBooking(sender, series string, mail time.Time) error {
	if err := s.load(); err != nil {
		return err
	}
	key, day := historyKey(sender, series), mail.UTC().Format(time.DateOnly)
	if slices.Contains(s.history[key], day) {
		return nil
	}
	s.history[key] = append(s.history[key], day)
	return save(s.historyPath(), s.history)
}

// BookedWithin tells whether an invoice of the sender was booked in the series
// whose mail is less than d away from this one, before or after.
func (s *Store) BookedWithin(sender, series string, mail time.Time, d time.Duration) bool {
	day := mail.UTC().Truncate(24 * time.Hour)
	return slices.ContainsFunc(s.history[historyKey(sender, series)], func(v string) bool {
		booked, err := time.Parse(time.DateOnly, v)
		return err != nil || day.Sub(booked).Abs() < d
	})
}

func historyKey(sender, series string) string {
	sum := sha256.Sum256([]byte("sender\n" + strings.ToLower(sender) + "\n" + series))
	return hex.EncodeToString(sum[:])
}

func save(path string, values any) error {
	data, err := json.MarshalIndent(values, "", "  ")
	if err == nil {
		err = atomicfile.Write(path, data)
	}
	if err != nil {
		return fmt.Errorf("save finished invoices: %w", err)
	}
	return nil
}
