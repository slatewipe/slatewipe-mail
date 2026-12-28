package setup

import (
	"slices"
	"strings"
)

type provider struct{ server, hint string }

const appPassword = "You need an app password: a separate password only for this tool. " //nolint:gosec // a text

var (
	gmail  = provider{"imap.gmail.com:993", appPassword + "Create it at https://myaccount.google.com/apppasswords"}
	icloud = provider{"imap.mail.me.com:993", appPassword + "Create it at https://account.apple.com"}
	yahoo  = provider{"imap.mail.yahoo.com:993", appPassword + "Create it in the security settings of your account."}
	gmxNet = provider{"imap.gmx.net:993", "Turn on IMAP in the settings of GMX first."}
	gmxCom = provider{"imap.gmx.com:993", "Turn on IMAP in the settings of GMX first."}
	webDe  = provider{"imap.web.de:993", "Turn on IMAP in the settings of WEB.DE first."}
)

func providerOf(user string) provider {
	d := domain(user)
	switch d {
	case "":
		return provider{}
	case "gmail.com", "googlemail.com":
		return gmail
	case "icloud.com", "me.com", "mac.com":
		return icloud
	case "yahoo.com", "yahoo.de":
		return yahoo
	case "gmx.de", "gmx.net", "gmx.at", "gmx.ch":
		return gmxNet
	case "gmx.com":
		return gmxCom
	case "web.de":
		return webDe
	}
	return provider{server: "imap." + d + ":993"} // only a guess, the user sees and confirms it
}

func isMicrosoft(user string) bool {
	name, ending, _ := strings.Cut(domain(user), ".")
	return slices.Contains([]string{"outlook", "hotmail", "live", "msn"}, name) && !strings.Contains(ending, ".")
}

func domain(user string) string {
	_, d, _ := strings.CutLast(user, "@")
	return strings.ToLower(d)
}
