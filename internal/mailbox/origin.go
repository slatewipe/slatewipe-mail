package mailbox

import (
	"bytes"
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/emersion/go-message/mail"
	"github.com/emersion/go-msgauth/dkim"
	"golang.org/x/net/publicsuffix"
)

const (
	maxSignatures = 10
	lookupTimeout = 10 * time.Second
)

// Origin tells whether a mail really comes from the domain of its sender. The
// zero value means that nobody checked.
type Origin struct {
	Proven bool
	Reason string // why it is not proven
	// ID tells that the signature covers the Message-ID too. Without that,
	// whoever has the mail can send it again under a new ID, validly signed.
	ID bool
}

type lookupTXT func(domain string) ([]string, error)

func lookup(ctx context.Context) lookupTXT {
	return func(domain string) ([]string, error) {
		limited, cancel := context.WithTimeout(ctx, lookupTimeout)
		defer cancel()
		return net.DefaultResolver.LookupTXT(limited, domain)
	}
}

// checkOrigin verifies the DKIM signatures itself. The mail server may have
// noted its own result in the mail, but a sender can write such a note too.
func checkOrigin(raw []byte, h mail.Header, txt lookupTXT) Origin {
	// Of a repeated field, one is signed and another one may be shown.
	for _, key := range []string{"From", "Subject", "Date"} {
		if len(h.Values(key)) != 1 {
			return Origin{Reason: "the mail has no or several fields “" + key + "”"}
		}
	}
	from, err := h.AddressList("From")
	if err != nil || len(from) != 1 {
		return Origin{Reason: "the mail does not have exactly one sender"}
	}
	_, domain, _ := strings.CutLast(from[0].Address, "@")

	signatures, err := dkim.VerifyWithOptions(bytes.NewReader(raw), &dkim.VerifyOptions{LookupTXT: txt, MaxVerifications: maxSignatures})
	if err != nil && !errors.Is(err, dkim.ErrTooManySignatures) {
		return Origin{Reason: "the signature of the mail is not readable"}
	}
	reason, others, proven := "", []string{}, false
	for _, s := range signatures {
		if !sameOwner(s.Domain, domain) {
			if s.Err == nil { // for example the service that sent the mail
				others = append(others, s.Domain)
			}
			continue
		}
		switch {
		case s.Err == nil && signs(s, "Subject") && signs(s, "Date"):
			if signs(s, "Message-ID") {
				return Origin{Proven: true, ID: true}
			}
			proven = true // another signature may cover the ID
		case s.Err == nil:
			reason = "the signature does not cover subject and date"
		case dkim.IsTempFail(s.Err):
			reason = "the signature could not be checked just now"
		default:
			reason = "the signature of the sender is not valid"
		}
	}
	switch {
	case proven:
		return Origin{Proven: true}
	case reason != "":
	case len(others) > 0:
		reason = "the mail is only signed by " + strings.Join(others, " and ") + ", not by the domain of the sender"
	default:
		reason = "the mail is not signed by the domain of the sender"
	}
	return Origin{Reason: reason}
}

func signs(s *dkim.Verification, field string) bool {
	return slices.ContainsFunc(s.HeaderKeys, func(k string) bool { return strings.EqualFold(k, field) })
}

// sameOwner is the relaxed rule of DMARC: mail.power.example may sign for
// power.example, but one customer of github.io not for another.
func sameOwner(a, b string) bool {
	a, b = strings.ToLower(a), strings.ToLower(b)
	if a == b {
		return a != ""
	}
	ownerA, errA := publicsuffix.EffectiveTLDPlusOne(a)
	ownerB, errB := publicsuffix.EffectiveTLDPlusOne(b)
	return errA == nil && errB == nil && ownerA == ownerB
}
