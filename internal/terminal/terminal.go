// Package terminal prints and asks.
package terminal

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// ErrQuit means that the user ended the input or pressed Ctrl-C.
var ErrQuit = errors.New("quit")

type Terminal struct {
	out io.Writer
	in  *bufio.Reader
}

func New(in io.Reader, out io.Writer) *Terminal {
	return &Terminal{out: out, in: bufio.NewReader(in)}
}

func (t *Terminal) Printf(format string, args ...any) { fmt.Fprintf(t.out, format, args...) }

// read waits on the side, so that Ctrl-C works too. It reads only when asked:
// in between, other programs may ask for a passphrase on the same terminal.
func (t *Terminal) read(ctx context.Context, prompt string) (string, error) {
	t.Printf("%s", prompt)
	if ctx.Err() != nil {
		return "", ErrQuit
	}
	type result struct {
		line string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		line, err := t.in.ReadString('\n')
		done <- result{line, err}
	}()
	select {
	case <-ctx.Done():
		t.Printf("\n")
		return "", ErrQuit
	case r := <-done:
		if r.err != nil { // Ctrl-D
			t.Printf("\n")
			return "", ErrQuit
		}
		return strings.TrimSpace(r.line), nil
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
		}
		t.Printf("     ! %s\n", err)
	}
}

// Choose shows a numbered list and returns the index of the choice. Enter
// means current; -1 for none.
func (t *Terminal) Choose(ctx context.Context, name string, options []string, current int) (int, error) {
	for i, o := range options {
		t.Printf("     %d) %s\n", i+1, o)
	}
	preset := ""
	if current >= 0 {
		preset = strconv.Itoa(current + 1)
	}
	choice := 0
	_, err := t.Field(ctx, name, preset, func(s string) (err error) {
		if choice, err = strconv.Atoi(s); err != nil || choice < 1 || choice > len(options) {
			return fmt.Errorf("type a number from 1 to %d", len(options))
		}
		return nil
	})
	return choice - 1, err
}
