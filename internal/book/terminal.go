package book

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Terminal prints and asks. Reading happens on the side, so that Ctrl-C also
// works while waiting for an answer.
type Terminal struct {
	out   io.Writer
	lines chan string
}

func NewTerminal(in io.Reader, out io.Writer) *Terminal {
	t := &Terminal{out: out, lines: make(chan string)}
	go func() {
		defer close(t.lines)
		for s := bufio.NewScanner(in); s.Scan(); {
			t.lines <- s.Text()
		}
	}()
	return t
}

func (t *Terminal) Printf(format string, args ...any) { fmt.Fprintf(t.out, format, args...) }

func (t *Terminal) read(ctx context.Context, prompt string) (string, error) {
	t.Printf("%s", prompt)
	select {
	case <-ctx.Done():
		t.Printf("\n")
		return "", errQuit
	case line, ok := <-t.lines:
		if !ok { // Ctrl-D
			t.Printf("\n")
			return "", errQuit
		}
		return strings.TrimSpace(line), nil
	}
}

// Ask returns the answer in lower case.
func (t *Terminal) Ask(ctx context.Context, prompt string) (string, error) {
	s, err := t.read(ctx, prompt)
	return strings.ToLower(s), err
}

// Field asks until check accepts the value. Enter means current.
func (t *Terminal) Field(ctx context.Context, name, current string, check func(string) error) (string, error) {
	prompt := "     " + name + ": "
	if current != "" {
		prompt = fmt.Sprintf("     %s [%s]: ", name, current)
	}
	for {
		s, err := t.read(ctx, prompt)
		if err != nil {
			return "", err
		}
		if s == "" {
			s = current
		}
		if err = check(s); err == nil {
			return s, nil
		} else if errors.Is(err, errQuit) {
			return "", err
		}
		t.Printf("     ! %s\n", err)
	}
}
