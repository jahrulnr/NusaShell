package appbrowser

import (
	"net/netip"
	"net/url"
	"strings"
	"unicode"

	"golang.org/x/net/idna"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// addressTarget is the owner address bar's one classification, shared by
// Start and the live view's navigate input: typed text that is a URL or a
// bare address navigates, and anything else becomes a Google search.
// Explicit http(s) input — even malformed — keeps normalizeURL's verdict,
// and so does any other explicit scheme://, which it refuses. A scheme is
// recognized only at the start: "://" inside a search phrase or a URL's
// own path or query is text, not a scheme.
func addressTarget(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "about:blank" {
		return normalizeURL(raw)
	}
	// An absolute local path is a file, not an address: the bar refuses
	// it so the file opens through the file view instead.
	if localPath(raw) {
		return "", apperror.New(400, "To open a file, use Open in browser.", nil)
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return normalizeURL(raw)
	}
	// "http:8080" and "https:/nas" are malformed explicit addresses, not
	// searches and not bare hosts.
	if strings.HasPrefix(lower, "http:") || strings.HasPrefix(lower, "https:") {
		return "", apperror.New(400, "url must be an http or https address", nil)
	}
	if scheme, _, ok := strings.Cut(raw, "://"); ok && isURLScheme(scheme) {
		return normalizeURL(raw)
	}
	// The authority is what a URL parser reads before the path; userinfo
	// in a scheme-less address is never forwarded to a search —
	// user:password@host is refused, anything else with @ is text. The
	// refusal runs before the whitespace rule because a password may
	// hold spaces; it yields only when the putative username does.
	authority := raw
	if i := strings.IndexAny(authority, "/?#"); i >= 0 {
		authority = authority[:i]
	}
	if i := strings.LastIndex(authority, "@"); i >= 0 {
		userinfo := authority[:i]
		if before, _, ok := strings.Cut(userinfo, ":"); ok {
			if !strings.ContainsFunc(before, unicode.IsSpace) {
				return "", apperror.New(400, "url must be an http or https address", nil)
			}
		} else {
			return googleSearch(raw), nil
		}
	}
	if strings.IndexFunc(raw, unicode.IsSpace) >= 0 {
		return googleSearch(raw), nil
	}
	// An unbracketed v6 literal carries no port — its colons are all
	// address — so it gets brackets before the URL parser sees it.
	candidate := raw
	if addr, err := netip.ParseAddr(authority); err == nil && addr.Is6() {
		candidate = "[" + authority + "]" + raw[len(authority):]
	} else if strings.HasPrefix(authority, "[") {
		// Brackets make the colons unambiguous, but only a real v6
		// literal may wear them: the URL parser accepts other text.
		end := strings.Index(authority, "]")
		if end < 0 {
			return googleSearch(raw), nil
		}
		addr, err := netip.ParseAddr(authority[1:end])
		if err != nil || !addr.Is6() {
			return googleSearch(raw), nil
		}
	}
	// The parser reads the host, brackets, and port; anything it refuses
	// — a bad port, stray brackets — is a search, not an address.
	u, err := url.Parse("http://" + candidate)
	if err != nil {
		return googleSearch(raw), nil
	}
	host := u.Hostname()
	if host == "" {
		return googleSearch(raw), nil
	}
	// A confirmed bare address navigates under the scheme bareHostScheme
	// picks; prepending it also keeps an inner "://" in the path or query
	// from being read as the address's own scheme.
	navigate := bareHostScheme(candidate) + candidate
	if _, err := netip.ParseAddr(host); err == nil {
		return normalizeURL(navigate)
	}
	// A trailing root dot is part of the name, not a label.
	name := strings.TrimSuffix(host, ".")
	if name == "" {
		return googleSearch(raw), nil
	}
	if strings.EqualFold(name, "localhost") {
		return normalizeURL(navigate)
	}
	// Single-label names and numeric dotted tokens that are not IP
	// literals — 999.999.999.999 — are searches, not domains.
	if !strings.Contains(name, ".") || isNumericDotted(name) {
		return googleSearch(raw), nil
	}
	// A multi-label DNS name navigates when it is syntactically valid;
	// idna's lookup profile is the validator, IDN included. Its ToASCII
	// tolerates empty labels and overlong ones, so the ASCII form's
	// labels are checked too.
	ascii, err := idna.Lookup.ToASCII(name)
	if err != nil || len(ascii) > 253 {
		return googleSearch(raw), nil
	}
	for label := range strings.SplitSeq(ascii, ".") {
		if label == "" || len(label) > 63 {
			return googleSearch(raw), nil
		}
	}
	return normalizeURL(navigate)
}

// localPath reports whether raw reads as an absolute local path —
// "/x", "~/x", "C:\x" — rather than an address or a search. A leading
// "//" stays a protocol-relative URL's shape, not a path's.
func localPath(raw string) bool {
	if strings.HasPrefix(raw, "\\") ||
		(strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//")) ||
		strings.HasPrefix(raw, "~/") || strings.HasPrefix(raw, "~\\") {
		return true
	}
	if len(raw) < 3 || raw[1] != ':' || (raw[2] != '\\' && raw[2] != '/') {
		return false
	}
	return raw[0] >= 'A' && raw[0] <= 'Z' || raw[0] >= 'a' && raw[0] <= 'z'
}

// googleSearch is the address bar's answer to ordinary text: a Google
// search for exactly what was typed.
func googleSearch(raw string) string {
	q := url.Values{}
	q.Set("q", raw)
	return "https://www.google.com/search?" + q.Encode()
}

// isURLScheme reports whether s is a URL scheme token: a letter followed
// by letters, digits, '+', '-', or '.'.
func isURLScheme(s string) bool {
	if s == "" || !isASCIILetter(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !isASCIILetter(c) && !isDigit(c) && c != '+' && c != '-' && c != '.' {
			return false
		}
	}
	return true
}

func isASCIILetter(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// isNumericDotted reports a host made only of digits and dots — an IP
// literal's shape that failed to parse.
func isNumericDotted(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return r != '.' && (r < '0' || r > '9') }) < 0
}
