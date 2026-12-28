package mailbox

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMatch(t *testing.T) {
	tests := map[string]struct {
		filter           Filter
		address, subject string
		want             bool
	}{
		"no filter":            {Filter{}, "a@b.example", "x", true},
		"address":              {Filter{From: []string{"Bill@Power.example"}}, "bill@power.example", "", true},
		"other address":        {Filter{From: []string{"bill@power.example"}}, "xbill@power.example", "", false},
		"domain":               {Filter{From: []string{"power.example"}}, "bill@power.example", "", true},
		"domain with @":        {Filter{From: []string{"@power.example"}}, "bill@power.example", "", true},
		"subdomain":            {Filter{From: []string{"power.example"}}, "bill@mail.power.example", "", true},
		"similar domain":       {Filter{From: []string{"power.example"}}, "bill@notpower.example", "", false},
		"longer domain":        {Filter{From: []string{"power.example"}}, "bill@power.example.evil", "", false},
		"domain in local part": {Filter{From: []string{"power.example"}}, "power.example@evil.example", "", false},
		"no sender":            {Filter{From: []string{"power.example"}}, "", "", false},
		"empty text":           {Filter{From: []string{""}}, "", "", false},
		"subject":              {Filter{Subject: []string{"bill", "RECHNUNG für"}}, "", "Ihre Rechnung für Mai", true},
		"other subject":        {Filter{Subject: []string{"bill"}}, "", "Hello", false},
		"both":                 {Filter{From: []string{"b.example"}, Subject: []string{"bill"}}, "a@b.example", "Your bill", true},
		"only one of both":     {Filter{From: []string{"b.example"}, Subject: []string{"bill"}}, "a@b.example", "Hello", false},
	}
	for name, tt := range tests {
		if got := tt.filter.Match(tt.address, tt.subject); got != tt.want {
			t.Errorf("%s: got %v", name, got)
		}
	}
}

func TestFilterOnServer(t *testing.T) {
	file := part("application/pdf", `attachment; filename="a.pdf"`, pdf)
	from := func(address, raw string) string {
		return strings.Replace(raw, "Stadtwerke <billing@example.com>", address, 1)
	}
	mails := map[string]time.Time{
		from("Shop <Shop@a.example>", build("=?utf-8?q?Rechnung_f=C3=BCr_Mai?=", file)): time.Now(),
		from("shop@a.example", build("Newsletter", file)):                               time.Now(),
		from("Ben <ben@b.example>", build("Rechnung", file)):                            time.Now(),
		from("Clara <clara@b.example>", build("Hello")):                                 time.Now(), // no attachment
	}
	addr, tlsConfig, _ := serve(t, mails)
	b, err := signIn(t.Context(), addr, "username", "password", tlsConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	senders, err := b.Senders("Rechnungen für uns", time.Now().AddDate(0, 0, -90))
	if got := fmt.Sprint(senders); err != nil || got != "[{shop@a.example 2} {ben@b.example 1}]" {
		t.Errorf("senders = %s, %v", got, err)
	}

	f, err := b.Open("Rechnungen für uns")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for m, err := range f.Mails(time.Now().AddDate(0, 0, -90), []Filter{
		{From: []string{"a.example"}, Subject: []string{"rechnung für"}},
		{From: []string{"b.example"}},
		{From: []string{"clara@b.example"}}, // never reached
	}) {
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprint(m.Rule, " ", m.From, ": ", m.Subject))
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"0 Shop: Rechnung für Mai", "1 Ben: Rechnung", "1 Clara: Hello"}) {
		t.Errorf("got %q", got)
	}
}
