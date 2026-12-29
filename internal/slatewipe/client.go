// Package slatewipe is a small client for the Slatewipe API,
// https://slatewipe.app/docs.
package slatewipe

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	attempts = 3
	// maxWait: a longer Retry-After means the daily limit.
	maxWait     = 65 * time.Second
	maxResponse = 4 << 20
)

type Client struct {
	base, key string
	http      *http.Client
	sleep     func(context.Context, time.Duration) error
}

// New needs https, except for a server on this machine, so that the key never
// crosses the network unencrypted.
func New(server, key string) (*Client, error) {
	u, err := url.Parse(server)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("slatewipe.url %q is not a web address", server)
	}
	if ip := net.ParseIP(u.Hostname()); u.Scheme != "https" && (u.Scheme != "http" || u.Hostname() != "localhost" && !ip.IsLoopback()) {
		return nil, fmt.Errorf("slatewipe.url %q must start with https://", server)
	}
	return &Client{
		base: strings.TrimRight(server, "/") + "/v1",
		key:  key,
		http: &http.Client{
			Timeout: 2 * time.Minute, // a scan may take over a minute
			// The API never redirects. Following one could hand the key to another server.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		sleep: sleep,
	}, nil
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// Error is an answer of the API that is not a success (RFC 9457).
type Error struct {
	Status int    `json:"-"`
	Type   string `json:"type"`
	Title  string `json:"title"`
	Field  string `json:"field"`
	Detail string `json:"detail"`
}

func (e *Error) Error() string {
	s := fmt.Sprintf("Slatewipe answered %d %s", e.Status, e.Title)
	if e.Field != "" {
		s += " (" + e.Field + ")"
	}
	if e.Detail != "" {
		s += ": " + e.Detail
	}
	return s
}

type Group struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Currency string   `json:"currency"`
	Members  []Member `json:"members"`
}

type Member struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	IsMe bool   `json:"isMe"`
	Left bool   `json:"left"`
}

// Draft is what the AI read. Amounts are integers in the smallest unit.
type Draft struct {
	Merchant string `json:"merchant"`
	Category string `json:"category"`
	Date     string `json:"date"` // empty: not readable
	Currency string `json:"currency"`
	Total    int64  `json:"total"` // 0: not readable
	Warnings []struct {
		Code string `json:"code"`
	} `json:"warnings"`
}

type Expense struct {
	ID       string  `json:"id"`
	Title    string  `json:"title"`
	Category string  `json:"category,omitempty"`
	Amount   int64   `json:"amount"`
	Currency string  `json:"currency"`
	Date     string  `json:"date"`
	PaidBy   []Payer `json:"paidBy"`
	Split    Split   `json:"split"`
}

type Payer struct {
	MemberID string `json:"memberId"`
	Amount   int64  `json:"amount"`
}

type Split struct {
	Mode    string       `json:"mode"`
	Entries []SplitEntry `json:"entries"`
}

type SplitEntry struct {
	MemberID string `json:"memberId"`
}

// File is a receipt as it was in the mail.
type File struct {
	Type string
	Data []byte
	Key  string // hash of Data
}

func (c *Client) Group(ctx context.Context, id string) (Group, error) {
	var g Group
	return g, c.do(ctx, http.MethodGet, "/groups/"+url.PathEscape(id), body{}, "", &g)
}

// Groups returns all groups of the owner of the key.
func (c *Client) Groups(ctx context.Context) ([]Group, error) {
	var r struct {
		Items []Group `json:"items"`
	}
	return r.Items, c.do(ctx, http.MethodGet, "/groups", body{}, "", &r)
}

// ScanAllowed tells whether the key may scan and the AI may read receipts.
func (c *Client) ScanAllowed(ctx context.Context) (bool, error) {
	var r struct {
		Consents    []string `json:"consents"`
		Selected    string   `json:"selected"`
		SelectedKey string   `json:"selectedKey"`
	}
	err := c.do(ctx, http.MethodGet, "/me/receipt-model", body{}, "", &r)
	return r.SelectedKey != "" || slices.Contains(r.Consents, r.Selected), err
}

// Scan has the AI read a receipt. Nothing is booked. Scanning the same file
// again within 24 hours returns the first answer and does not cost a scan.
// currency is the group's: amounts of an invoice that names no currency come
// in its minor units, so 1200 yen are 1200 and not 120000.
func (c *Client) Scan(ctx context.Context, f File, currency string) (Draft, error) {
	b, err := upload(f, "currency", currency)
	if err != nil {
		return Draft{}, err
	}
	var r struct {
		Draft Draft `json:"draft"`
	}
	// The key covers the whole request: the same file for another currency is another scan.
	return r.Draft, c.do(ctx, http.MethodPost, "/receipts", b, "scan-"+currency+"-"+f.Key, &r)
}

// CreateExpense uses the ID in e. The server accepts each ID once, even after
// the expense was deleted; then the answer is 409.
func (c *Client) CreateExpense(ctx context.Context, groupID string, e Expense) error {
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodPost, "/groups/"+url.PathEscape(groupID)+"/expenses", body{data, "application/json"}, rand.Text(), nil)
}

// FindExpense tells whether an expense exists and has a receipt.
func (c *Client) FindExpense(ctx context.Context, groupID, id string) (exists, hasReceipt bool, err error) {
	var r struct {
		Receipt *struct{} `json:"receipt"`
	}
	err = c.do(ctx, http.MethodGet, expensePath(groupID, id), body{}, "", &r)
	if e, ok := errors.AsType[*Error](err); ok && e.Status == http.StatusNotFound {
		return false, false, nil
	}
	return err == nil, r.Receipt != nil, err
}

func (c *Client) AttachReceipt(ctx context.Context, groupID, expenseID string, f File) error {
	b, err := upload(f)
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodPut, expensePath(groupID, expenseID)+"/receipt", b, "", nil)
}

func expensePath(groupID, id string) string {
	return "/groups/" + url.PathEscape(groupID) + "/expenses/" + url.PathEscape(id)
}

type body struct {
	data        []byte
	contentType string
}

// upload builds the form. The API compares repeated requests byte by byte, so
// the boundary must not be random; the hash of the file cannot be in the file.
// upload builds the form with the file and text fields (name, value, ...).
func upload(f File, fields ...string) (body, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	if err := w.SetBoundary("slw" + f.Key); err != nil {
		return body{}, err
	}
	for i := 0; i+1 < len(fields); i += 2 {
		if err := w.WriteField(fields[i], fields[i+1]); err != nil {
			return body{}, err
		}
	}
	part, err := w.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {`form-data; name="image"; filename="invoice"`},
		"Content-Type":        {f.Type},
	})
	if err != nil {
		return body{}, err
	}
	if _, err = part.Write(f.Data); err != nil {
		return body{}, err
	}
	if err = w.Close(); err != nil {
		return body{}, err
	}
	return body{buf.Bytes(), w.FormDataContentType()}, nil
}

// do sends a request and repeats it after network errors or when the server
// asks to wait. The Idempotency-Key makes sure that it runs only once.
func (c *Client) do(ctx context.Context, method, path string, b body, idempotencyKey string, out any) error {
	for attempt := 1; ; attempt++ {
		wait, err := c.once(ctx, method, path, b, idempotencyKey, out)
		if err == nil || wait < 0 || attempt == attempts || ctx.Err() != nil {
			return err
		}
		if err := c.sleep(ctx, wait); err != nil {
			return err
		}
	}
}

// once returns how long to wait before the next try, negative for never.
func (c *Client) once(ctx context.Context, method, path string, b body, idempotencyKey string, out any) (time.Duration, error) {
	const never = -1
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(b.data))
	if err != nil {
		return never, err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	if b.contentType != "" {
		req.Header.Set("Content-Type", b.contentType)
	}
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 2 * time.Second, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if err != nil {
		return 2 * time.Second, fmt.Errorf("read the answer of Slatewipe: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		e := &Error{Status: resp.StatusCode}
		_ = json.Unmarshal(data, e) // a proxy may answer with a web page
		return retryAfter(resp), e
	}
	if out == nil {
		return 0, nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return never, fmt.Errorf("understand the answer of Slatewipe: %w", err)
	}
	return 0, nil
}

func retryAfter(resp *http.Response) time.Duration {
	switch resp.StatusCode {
	case http.StatusBadGateway, http.StatusGatewayTimeout:
		return 2 * time.Second
	case http.StatusTooManyRequests, http.StatusConflict, http.StatusServiceUnavailable:
		s, err := strconv.Atoi(resp.Header.Get("Retry-After"))
		if d := time.Duration(s) * time.Second; err == nil && s >= 0 && d <= maxWait {
			return d
		}
	}
	return -1
}
