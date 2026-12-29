package book

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/slatewipe/slatewipe-mail/internal/mailbox"
	"github.com/slatewipe/slatewipe-mail/internal/slatewipe"
	"github.com/slatewipe/slatewipe-mail/internal/state"
	"github.com/slatewipe/slatewipe-mail/internal/terminal"
)

// fake is a Slatewipe server that remembers what was booked.
type fake struct {
	groups                       []string // of the created expenses
	draft                        slatewipe.Draft
	scanErr, createErr, attachTo error
	scans                        int
	scanCurrency                 string // of the last scan
	created                      []slatewipe.Expense
	receipts                     map[string]bool // expense ID → has a receipt
}

func (f *fake) Scan(_ context.Context, _ slatewipe.File, currency string) (slatewipe.Draft, error) {
	f.scanCurrency = currency
	f.scans++
	return f.draft, f.scanErr
}

func (f *fake) FindExpense(_ context.Context, _, id string) (exists, hasReceipt bool, err error) {
	has, ok := f.receipts[id]
	return ok, has, nil
}

func (f *fake) CreateExpense(_ context.Context, groupID string, e slatewipe.Expense) error {
	if f.createErr != nil {
		return f.createErr
	}
	f.created = append(f.created, e)
	f.groups = append(f.groups, groupID)
	f.receipts[e.ID] = false
	return nil
}

func (f *fake) AttachReceipt(_ context.Context, _, id string, _ slatewipe.File) error {
	if f.attachTo == nil {
		f.receipts[id] = true
	}
	return f.attachTo
}

var (
	group = slatewipe.Group{ID: "g", Name: "Flat share", Currency: "EUR", Members: []slatewipe.Member{
		{ID: "a", Name: "Anna", IsMe: true}, {ID: "b", Name: "Ben"}, {ID: "x", Name: "Old", Left: true},
	}}
	trip    = slatewipe.Group{ID: "t", Name: "Trip", Currency: "EUR", Members: []slatewipe.Member{{ID: "c", Name: "Clara"}}}
	good    = slatewipe.Draft{Merchant: "Stadtwerke Köln", Category: "housing", Date: "2026-12-20", Currency: "EUR", Total: 8460}
	invoice = mailbox.Attachment{Name: "invoice.pdf", Type: "application/pdf", Data: []byte("%PDF-1")}
	terms   = mailbox.Attachment{Name: "terms.pdf", Type: "application/pdf", Data: []byte("%PDF-2")}
)

func booker(t *testing.T, api *fake, answers string) (*Booker, *strings.Builder) {
	t.Helper()
	done, err := state.Open(filepath.Join(t.TempDir(), "done.json"))
	if err != nil {
		t.Fatal(err)
	}
	if api.receipts == nil {
		api.receipts = map[string]bool{}
	}
	var out strings.Builder
	return &Booker{API: api, Done: done, Targets: []Target{{Group: group, PaidBy: "a"}, {Group: trip, PaidBy: "c"}}, Term: terminal.New(strings.NewReader(answers), &out)}, &out
}

func mail(files ...mailbox.Attachment) []mailbox.Mail {
	return []mailbox.Mail{{From: "Stadtwerke", Subject: "Your invoice", Invoices: files}}
}

func problem(status int, kind, field string) error {
	return &slatewipe.Error{Status: status, Type: kind, Field: field}
}

func TestRun(t *testing.T) {
	doubtful := good
	doubtful.Warnings = append(doubtful.Warnings, struct {
		Code string `json:"code"`
	}{"itemsMismatch"})
	dollars := good
	dollars.Currency = "USD"
	noDate := good
	noDate.Date = ""
	tests := map[string]struct {
		api     fake
		answers string
		booked  string // title, amount, date
		stage   state.Stage
		output  string
		wantErr string
	}{
		"book": {fake{draft: good}, "b\n", "Stadtwerke Köln 8460 2026-12-20", state.Done, "84.60 EUR", ""},
		// The group's limit of receipts: the next run must not stop here again (ML101).
		"no room for receipts": {fake{draft: good, attachTo: problem(409, "", "receipts")}, "b\n", "Stadtwerke Köln 8460 2026-12-20", state.Done, "without the invoice", ""},
		// Not every 409 means that the ID was used (ML103).
		"group is full":         {fake{draft: good, createErr: problem(409, "", "entries")}, "b\n", "", state.New, "", "409"},
		"first try still runs":  {fake{draft: good, createErr: problem(409, "idempotency-in-progress", "")}, "b\n", "", state.New, "", "409"},
		"ID used before":        {fake{draft: good, createErr: problem(409, "", "")}, "b\n", "", state.Done, "deleted in Slatewipe", ""},
		"unclear answers":       {fake{draft: good}, "\nyes\nB\n", "Stadtwerke Köln 8460 2026-12-20", state.Done, "", ""},
		"skip":                  {fake{draft: good}, "s\n", "", state.Skipped, "", ""},
		"quit":                  {fake{draft: good}, "q\n", "", state.New, "come up again", ""},
		"end of input":          {fake{draft: good}, "", "", state.New, "come up again", ""},
		"edit":                  {fake{draft: good}, "e\nPower\n80,00\n\nb\n", "Power 8000 2026-12-20", state.Done, "", ""},
		"wrong values, again":   {fake{draft: good}, "e\n\n1.234\n12.34\n20.12.\n2026-12-01\nb\n", "Stadtwerke Köln 1234 2026-12-01", state.Done, "write the date like", ""},
		"quit while editing":    {fake{draft: good}, "e\nPower\n", "", state.New, "", ""},
		"doubts need an edit":   {fake{draft: doubtful}, "b\ne\n\n\n\nb\n", "Stadtwerke Köln 8460 2026-12-20", state.Done, "do not add up", ""},
		"doubts, not edited":    {fake{draft: doubtful}, "b\nb\n", "", state.New, "", ""},
		"other currency":        {fake{draft: dollars}, "e\n\n\n77.10\n\nb\n", "Stadtwerke Köln 7710 2026-12-20", state.Done, "about 84.60 USD. Enter the amount in EUR", ""},
		"date missing":          {fake{draft: noDate}, "b\ne\n\n\n\n2026-12-24\nb\n", "Stadtwerke Köln 8460 2026-12-24", state.Done, "Something is missing", ""},
		"scan without text":     {fake{scanErr: problem(400, "", "pdfText")}, "e\n\n9.99\n2026-12-24\nb\n", "Your invoice 999 2026-12-24", state.Done, "scan without text", ""},
		"consent missing":       {fake{scanErr: problem(409, "ai-consent-required", "aiConsent")}, "", "", state.New, "", "allow the AI provider"},
		"no scans left":         {fake{scanErr: problem(402, "", "receiptScans")}, "", "", state.New, "", "used up"},
		"server down":           {fake{scanErr: problem(503, "", "")}, "", "", state.New, "", "503"},
		"deleted before":        {fake{draft: good, createErr: problem(409, "", "")}, "b\n", "", state.Done, "deleted in Slatewipe", ""},
		"connection lost":       {fake{draft: good, attachTo: errors.New("lost")}, "b\n", "Stadtwerke Köln 8460 2026-12-20", state.Booked, "", "not attached yet"},
		"receipt not accepted":  {fake{draft: good, attachTo: problem(402, "", "receipts")}, "b\n", "Stadtwerke Köln 8460 2026-12-20", state.Done, "without the invoice", ""},
		"left members are free": {fake{draft: good}, "b\n", "Stadtwerke Köln 8460 2026-12-20", state.Done, "between Anna, Ben\n", ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			b, out := booker(t, &tt.api, tt.answers)
			err := b.Run(t.Context(), mail(invoice))
			if tt.wantErr == "" && err != nil || tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("got error %v, want %q", err, tt.wantErr)
			}
			booked := ""
			for _, e := range tt.api.created {
				booked = fmt.Sprintf("%s %d %s", e.Title, e.Amount, e.Date)
				if len(e.Split.Entries) != 2 || e.Split.Mode != "equal" || e.PaidBy[0] != (slatewipe.Payer{MemberID: "a", Amount: e.Amount}) {
					t.Errorf("split %+v, paid by %+v", e.Split, e.PaidBy)
				}
			}
			if booked != tt.booked || len(tt.api.created) > 1 {
				t.Errorf("booked %q (%d), want %q", booked, len(tt.api.created), tt.booked)
			}
			if got := b.Done.Stage(invoice.Key()); got != tt.stage {
				t.Errorf("stage %q, want %q", got, tt.stage)
			}
			if !strings.Contains(out.String(), tt.output) {
				t.Errorf("output misses %q:\n%s", tt.output, out)
			}
		})
	}
}

func TestResume(t *testing.T) {
	id := expenseID(group.ID, invoice.Key())
	tests := map[string]struct {
		receipts map[string]bool
		stage    state.Stage
		output   string
	}{
		"list lost, booked":      {map[string]bool{id: true}, state.New, "Already booked"},
		"only the receipt is up": {map[string]bool{id: false}, state.Booked, "invoice attached"},
		"deleted meanwhile":      {map[string]bool{}, state.Booked, "deleted in Slatewipe"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			api := &fake{draft: good, receipts: tt.receipts}
			b, out := booker(t, api, "")
			if err := b.Done.Set(invoice.Key(), tt.stage); err != nil {
				t.Fatal(err)
			}
			if err := b.Run(t.Context(), mail(invoice)); err != nil {
				t.Fatal(err)
			}
			if api.scans+len(api.created) != 0 || b.Done.Stage(invoice.Key()) != state.Done || !strings.Contains(out.String(), tt.output) {
				t.Errorf("%d scans, %d booked, output:\n%s", api.scans, len(api.created), out)
			}
		})
	}
}

func TestChoose(t *testing.T) {
	tests := map[string]struct {
		answers string
		scans   int
		terms   state.Stage
	}{
		"one":          {"3\n0\n1x\n1\nb\n", 1, state.Skipped},
		"all":          {"a\nb\ns\n", 2, state.Skipped},
		"numbers":      {"2, 1\nb\nb\n", 2, state.Done},
		"none":         {"n\n", 0, state.Skipped},
		"quit at once": {"q\n", 0, state.New},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			api := &fake{draft: good}
			b, _ := booker(t, api, tt.answers)
			if err := b.Run(t.Context(), mail(invoice, terms)); err != nil {
				t.Fatal(err)
			}
			if api.scans != tt.scans || b.Done.Stage(terms.Key()) != tt.terms {
				t.Errorf("%d scans, terms %q", api.scans, b.Done.Stage(terms.Key()))
			}
		})
	}
}

func TestInterrupted(t *testing.T) { // Ctrl-C while waiting for an answer
	ctx, cancel := context.WithCancel(t.Context())
	api := &fake{draft: good}
	b, _ := booker(t, api, "")
	r, w := io.Pipe() // nobody types
	defer func() { _ = w.Close() }()
	b.Term = terminal.New(r, io.Discard)
	time.AfterFunc(50*time.Millisecond, cancel)
	if err := b.Run(ctx, mail(invoice)); err != nil || len(api.created) != 0 {
		t.Errorf("got %v, %d booked", err, len(api.created))
	}
}

func TestCheck(t *testing.T) {
	for payer, want := range map[string]string{"a": "", "x": "has left", "": "not a member", "z": "not a member"} {
		err := Target{Group: group, PaidBy: payer}.Check()
		if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("payer %q: got %v, want %q", payer, err, want)
		}
	}
}

func TestExpenseID(t *testing.T) {
	id := expenseID("g", "k")
	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-8[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(id) {
		t.Errorf("%s is not a UUID", id)
	}
	if id != expenseID("g", "k") || id == expenseID("h", "k") || id == expenseID("g", "l") {
		t.Error("the ID must depend on group and file only")
	}
}

func TestTargets(t *testing.T) {
	api := &fake{draft: good}
	b, out := booker(t, api, "b\nb\n")
	mails := append(mail(invoice), mail(terms)...)
	mails[1].Rule = 1
	if err := b.Run(t.Context(), mails); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(api.groups) != "[g t]" || api.created[1].PaidBy[0].MemberID != "c" || len(api.created[1].Split.Entries) != 1 {
		t.Errorf("groups %v, expenses %+v", api.groups, api.created)
	}
	if !strings.Contains(out.String(), "→ Trip: paid by Clara") {
		t.Errorf("output:\n%s", out)
	}
}
