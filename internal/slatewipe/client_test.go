package slatewipe

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

type request struct{ method, path, idempotencyKey, body string }

// serve answers with the given responses in turn and records the requests.
func serve(t *testing.T, answers ...func(http.ResponseWriter)) (*Client, *[]request, *[]time.Duration) {
	t.Helper()
	var requests []request
	var waits []time.Duration
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		requests = append(requests, request{r.Method, r.URL.Path, r.Header.Get("Idempotency-Key"), string(data)})
		if r.Header.Get("Authorization") != "Bearer slw_test" {
			t.Error("the key is missing")
		}
		answers[min(len(requests), len(answers))-1](w)
	}))
	t.Cleanup(s.Close)
	c, err := New(s.URL, "slw_test")
	if err != nil {
		t.Fatal(err)
	}
	c.sleep = func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }
	return c, &requests, &waits
}

func answer(status int, body string, header ...string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		for i := 0; i < len(header); i += 2 {
			w.Header().Set(header[i], header[i+1])
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

var file = File{Type: "application/pdf", Data: []byte("%PDF-1"), Key: strings.Repeat("ab", 32)}

func TestScanIsRepeatable(t *testing.T) {
	c, requests, _ := serve(t, answer(200, `{"draft":{"merchant":"Shop","total":8460,"currency":"EUR","warnings":[{"code":"itemsMismatch"}]}}`))
	for range 2 {
		d, err := c.Scan(t.Context(), file, "JPY")
		if err != nil || d.Total != 8460 || d.Merchant != "Shop" || len(d.Warnings) != 1 {
			t.Fatalf("got %+v, %v", d, err)
		}
	}
	r := *requests
	if r[0] != r[1] || r[0].idempotencyKey == "" || !bytes.Contains([]byte(r[0].body), file.Data) {
		t.Errorf("both requests must be the same: %+v", r)
	}
	if !strings.Contains(r[0].body, "name=\"currency\"\r\n\r\nJPY\r\n") || !strings.Contains(r[0].idempotencyKey, "JPY") {
		t.Errorf("the scan must name the group's currency: key %q", r[0].idempotencyKey)
	}
}

func TestRetries(t *testing.T) {
	ok := answer(201, `{}`)
	tests := map[string]struct {
		answers []func(http.ResponseWriter)
		waits   []time.Duration
		status  int // of the error
	}{
		"gateway error":     {[]func(http.ResponseWriter){answer(502, "<html>"), ok}, []time.Duration{2 * time.Second}, 0},
		"asked to wait":     {[]func(http.ResponseWriter){answer(429, `{}`, "Retry-After", "7"), ok}, []time.Duration{7 * time.Second}, 0},
		"daily limit":       {[]func(http.ResponseWriter){answer(429, `{}`, "Retry-After", "3600"), ok}, nil, 429},
		"gives up":          {[]func(http.ResponseWriter){answer(502, "")}, []time.Duration{2 * time.Second, 2 * time.Second}, 502},
		"conflict is final": {[]func(http.ResponseWriter){answer(409, `{}`), ok}, nil, 409},
		"no redirects":      {[]func(http.ResponseWriter){answer(302, "", "Location", "https://example.com"), ok}, nil, 302},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			c, requests, waits := serve(t, tt.answers...)
			err := c.CreateExpense(t.Context(), "g", Expense{ID: "e"})
			status := 0
			if e, ok := errors.AsType[*Error](err); ok {
				status = e.Status
			}
			if status != tt.status || (err == nil) != (tt.status == 0) || !slices.Equal(*waits, tt.waits) {
				t.Errorf("got %v after waiting %v, want status %d after %v", err, *waits, tt.status, tt.waits)
			}
			for _, r := range *requests {
				if r != (*requests)[0] {
					t.Error("a retry must be the same request, or it could book twice")
				}
			}
		})
	}
}

func TestFindExpense(t *testing.T) {
	tests := map[string]struct {
		answer             func(http.ResponseWriter)
		exists, hasReceipt bool
		wantErr            bool
	}{
		"missing":         {answer(404, `{"title":"Not found"}`), false, false, false},
		"without receipt": {answer(200, `{"id":"e"}`), true, false, false},
		"null receipt":    {answer(200, `{"id":"e","receipt":null}`), true, false, false},
		"with receipt":    {answer(200, `{"id":"e","receipt":{"addedAt":"x"}}`), true, true, false},
		"wrong key":       {answer(401, `{"title":"Unauthorized"}`), false, false, true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			c, _, _ := serve(t, tt.answer)
			exists, hasReceipt, err := c.FindExpense(t.Context(), "g", "e")
			if exists != tt.exists || hasReceipt != tt.hasReceipt || (err != nil) != tt.wantErr {
				t.Errorf("got %v, %v, %v", exists, hasReceipt, err)
			}
		})
	}
}

func TestNew(t *testing.T) {
	for server, ok := range map[string]bool{
		"https://slatewipe.app": true, "http://localhost:8080": true, "http://127.0.0.1:8080": true,
		"http://slatewipe.app": false, "slatewipe.app": false, "ftp://localhost": false, "": false,
	} {
		if _, err := New(server, "k"); (err == nil) != ok {
			t.Errorf("New(%q): %v", server, err)
		}
	}
}
