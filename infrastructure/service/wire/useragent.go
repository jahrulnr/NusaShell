package wire

// userAgent names NusaShell and its home to the APIs it calls.
var userAgent = userAgentFor("dev")

func userAgentFor(version string) string {
	return "NusaShell/" + version + " (+https://github.com/jahrulnr/NusaShell)"
}

// UseVersion puts the linked version in UserAgent. main calls it once,
// before any request.
func UseVersion(version string) { userAgent = userAgentFor(version) }

// UserAgent is the User-Agent of every request to a third-party API. Set it
// before headers the owner configured, so theirs win.
func UserAgent() string { return userAgent }
