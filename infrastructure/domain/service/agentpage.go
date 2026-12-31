package service

import (
	"context"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// AgentPageWorkEnv is the environment variable every workload NusaShell
// launches for a room carries: "conv:<conversation id>" on the room's own
// tool processes, "agent:<agent id>" on an agent's process. A server that
// outlives its call still names the room it belongs to, so the page watcher
// can tell the thread's own servers from everyone else's.
const AgentPageWorkEnv = "NUSASHELL_WORK"

// AgentPageMarkerConv prefixes the marker of a room's own tool process.
const AgentPageMarkerConv = "conv:"

// AgentPageMarkerAgent prefixes the marker of an agent's process — one
// process serves every room bound to that agent.
const AgentPageMarkerAgent = "agent:"

// AgentPageMarkerMCP prefixes the marker of an MCP server process
// NusaShell launches for the owner's servers — "mcp:<server name>". Its
// own web UI may listen from before the turn's baseline, so only a URL
// that server's own tool result printed may open its port.
const AgentPageMarkerMCP = "mcp:"

// AgentPage is one loopback address tool-result text printed: the URL to
// open and the port it names.
type AgentPage struct {
	URL  string
	Port int
}

// agentPageURLRe finds http(s) addresses in text. The character class
// stops at whitespace and quotes so a URL inside a JSON string or prose
// still ends where the address does.
var agentPageURLRe = regexp.MustCompile(`https?://[^\s"'<>\x00-\x20]+`)

// agentPageBareRe finds the encoded form of the same address —
// "http%3A%2F%2Fhost%3Aport" — which is how a callback parameter carries a
// URL without spelling it.
var agentPageBareRe = regexp.MustCompile(`https?%3[Aa]%2[Ff]%2[Ff][^\s"'<>\x00-\x20]+`)

// agentPageOnRe finds the "HTTP on <addr> port <n>" line servers print
// instead of a URL — Python's http.server says "Serving HTTP on 0.0.0.0
// port 8000".
var agentPageOnRe = regexp.MustCompile(`(?i)\bHTTPS? on\s+(\S+)\s+port\s+(\d{1,5})\b`)

// agentPageAssignRe reports whether the text right before a URL match is
// a parameter assignment that makes the address a callback target, never
// a page to open: a query-string parameter ("?next=", "&url=") or one of
// the literal callback keys. A bare "url=" in prose — a slog line's
// "msg=listening url=http://…" — is not one.
var agentPageAssignRe = regexp.MustCompile(`(?:[?&][A-Za-z0-9_.\-]{1,64}(?:=|%3[Dd])|(?:redirect_uri|callback_url)(?:=|%3[Dd]))["']?$`)

// agentPageInnerRe finds an http(s) address inside a decoded parameter
// value.
var agentPageInnerRe = agentPageURLRe

// ExtractAgentPages finds the loopback page addresses one tool result's
// text names. It answers the pages themselves plus the ports named inside
// another URL — plain or percent-encoded — which a probe must never spend:
// one GET can use up a one-time sign-in callback listener. Path, query,
// and fragment survive; trailing punctuation and ANSI escapes do not.
func ExtractAgentPages(text string) (pages []AgentPage, innerPorts []int) {
	text = agentPageANSIEscape.ReplaceAllString(text, "")
	var inner []int
	seen := map[int]bool{}
	noteInner := func(port int) {
		if port > 0 && !seen[port] {
			seen[port] = true
			inner = append(inner, port)
		}
	}
	// pages keeps every distinct normalized explicit URL in
	// first-appearance order — different hosts or paths on one port are
	// different pages. Bare "HTTP on … port N" forms are appended after
	// the explicit URLs, only when no explicit URL shares their scheme,
	// hostname, and effective port.
	seenPage := map[string]bool{}
	type origin struct {
		scheme string
		host   string
		port   int
	}
	explicit := map[origin]bool{}
	add := func(raw string) {
		raw = trimAgentPageURL(raw)
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return
		}
		if !agentPageLoopbackHost(u.Hostname()) {
			return
		}
		// A wildcard bind answers on loopback but browsers refuse the
		// 0.0.0.0/[::] host — the page opens on 127.0.0.1 instead.
		if ip, perr := netip.ParseAddr(u.Hostname()); perr == nil && ip.IsUnspecified() {
			host := "127.0.0.1"
			if p := u.Port(); p != "" {
				host += ":" + p
			}
			u.Host = host
			raw = u.String()
		}
		port := u.Port()
		if port == "" {
			if u.Scheme == "https" {
				port = "443"
			} else {
				port = "80"
			}
		}
		n, err := strconv.Atoi(port)
		if err != nil || n <= 0 || n > 65535 {
			return
		}
		if seenPage[raw] {
			return
		}
		seenPage[raw] = true
		pages = append(pages, AgentPage{URL: raw, Port: n})
		explicit[origin{scheme: u.Scheme, host: agentPageOriginHost(u.Hostname()), port: n}] = true
	}
	// Every top-level address: a loopback one is a page, and every one's
	// parameters are searched for addresses it carries — those are inner.
	for _, m := range agentPageURLRe.FindAllStringIndex(text, -1) {
		raw := text[m[0]:m[1]]
		// The assignment that makes an address a callback sits right
		// before it; only the tail of the preceding text is read.
		prefix := text[:m[0]]
		if len(prefix) > 256 {
			prefix = prefix[len(prefix)-256:]
		}
		if agentPageAssignRe.MatchString(prefix) {
			if p := agentPagePortOf(raw); p > 0 {
				noteInner(p)
			}
			continue
		}
		add(raw)
		u, err := url.Parse(trimAgentPageURL(raw))
		if err != nil {
			continue
		}
		for _, vs := range u.Query() {
			for _, v := range vs {
				for _, inner := range agentPageInnerRe.FindAllString(v, -1) {
					if p := agentPagePortOf(inner); p > 0 {
						noteInner(p)
					}
				}
			}
		}
		if u.Fragment != "" {
			for _, inner := range agentPageInnerRe.FindAllString(u.Fragment, -1) {
				if p := agentPagePortOf(inner); p > 0 {
					noteInner(p)
				}
			}
		}
	}
	// Percent-encoded addresses never match the plain pattern; they name
	// a port all the same.
	for _, m := range agentPageBareRe.FindAllString(text, -1) {
		decoded, err := url.PathUnescape(m)
		if err != nil {
			continue
		}
		if p := agentPagePortOf(decoded); p > 0 {
			noteInner(p)
		}
	}
	// Bare forms come after every explicit URL: one is added only when
	// no explicit page shares its scheme, hostname, and effective port —
	// a bare line for another address on the same port still counts.
	bareSeen := map[string]bool{}
	for _, m := range agentPageOnRe.FindAllStringSubmatch(text, -1) {
		host, portRaw := m[1], m[2]
		port, err := strconv.Atoi(portRaw)
		if err != nil || port <= 0 || port > 65535 || !agentPageLoopbackHost(host) {
			continue
		}
		open := host
		switch {
		case open == "0.0.0.0" || open == "::" || open == "":
			open = "127.0.0.1"
		case strings.HasPrefix(open, "["):
			open = "127.0.0.1"
		}
		raw := "http://" + open + ":" + portRaw + "/"
		if bareSeen[raw] {
			continue
		}
		bareSeen[raw] = true
		u, err := url.Parse(raw)
		if err != nil {
			continue
		}
		if explicit[origin{scheme: u.Scheme, host: agentPageOriginHost(u.Hostname()), port: port}] {
			continue
		}
		pages = append(pages, AgentPage{URL: raw, Port: port})
	}
	return pages, inner
}

// agentPageOriginHost normalizes a hostname for the explicit-versus-bare
// origin comparison: case and a trailing root dot carry no meaning.
func agentPageOriginHost(host string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
}

// agentPagePortOf answers the port a loopback address names, 0 when it
// has none the watcher could use — a non-loopback address's port is
// never a local server's.
func agentPagePortOf(raw string) int {
	u, err := url.Parse(trimAgentPageURL(raw))
	if err != nil || u.Host == "" || !agentPageLoopbackHost(u.Hostname()) {
		return 0
	}
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			return 443
		}
		return 80
	}
	n, err := strconv.Atoi(port)
	if err != nil {
		return 0
	}
	return n
}

// agentPageLoopbackHost reports whether host names this machine: a
// loopback literal, localhost, or the unspecified address a server binds
// to answer every interface — 0.0.0.0 and [::] included.
func agentPageLoopbackHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "localhost" || host == "ip6-localhost" {
		return true
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	return addr.IsLoopback() || addr.IsUnspecified()
}

// agentPageANSIEscape matches one ANSI escape sequence — the color and
// cursor codes a dev server's log line carries.
var agentPageANSIEscape = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]|\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)")

// trimAgentPageURL drops the punctuation prose puts after an address —
// a sentence's period, a closing quote's sibling, a markdown paren — and
// balances brackets the address itself opened.
func trimAgentPageURL(raw string) string {
	raw = strings.TrimRight(raw, ".,;:!?'")
	for strings.HasSuffix(raw, ")") && strings.Count(raw, "(") < strings.Count(raw, ")") {
		raw = raw[:len(raw)-1]
	}
	for strings.HasSuffix(raw, "]") && strings.Count(raw, "[") < strings.Count(raw, "]") {
		raw = raw[:len(raw)-1]
	}
	return raw
}

// AgentPagePort is everything the domain needs to decide whether one
// listening port may be shown for the watching turn.
type AgentPagePort struct {
	// Addr is the port's bound address — "127.0.0.1", "0.0.0.0", "[::1]".
	Addr string
	Port int
	// PID is the holder's process id; 0 when no holder was found.
	PID int
	// Marker is the holder's NUSASHELL_WORK value; meaningful only when
	// Readable.
	Marker string
	// Readable reports whether the holder's environment was read. A
	// holder whose environment cannot be read — another user's process,
	// a kernel socket — may still be ours when the turn printed its port.
	Readable bool
	// ConvID and AgentID name the watching turn's room and agent; AgentID
	// is empty for a provider room.
	ConvID  string
	AgentID string
	// Printed reports that this turn's tool results named the port.
	Printed bool
	// Source names the MCP server whose tool result printed the port —
	// "" when an ordinary tool result did. It is the provenance half of
	// the mcp: marker rule.
	Source string
	// Baseline reports that the port was already listening when the
	// watch began — normally disqualifying; an mcp-held port the same
	// server printed is the one exemption.
	Baseline bool
	// AgentRan reports that another thread of the same agent ran since
	// the watcher's baseline — an agent-held port then needs the print.
	AgentRan bool
	// Inner reports that the port was named inside another URL — a
	// callback listener a probe could spend.
	Inner bool
	// OwnPID is this process's id; its own listeners never open.
	OwnPID int
}

// agentPageDebuggerPort is the Node.js inspector's default port; a
// debugger under the agent's control is never a page to open.
const agentPageDebuggerPort = 9229

// MayShow reports whether the port may be opened for the watching turn:
// held by this thread's own marker — a conv marker, or an agent marker
// when the turn printed the port or no other thread of that agent ran —
// or by a holder whose environment cannot be read when the turn printed
// it. An mcp:<server> holder answers only a URL that same server's tool
// result printed, baseline or not; a baseline port otherwise stays
// closed. Everything else stays closed.
func (p AgentPagePort) MayShow() bool {
	if p.Inner || p.Port <= 0 || p.Port > 65535 || p.Port == agentPageDebuggerPort {
		return false
	}
	if p.PID != 0 && p.OwnPID != 0 && p.PID == p.OwnPID {
		return false
	}
	if !agentPageListenerAddr(p.Addr) {
		return false
	}
	if server, ok := strings.CutPrefix(p.Marker, AgentPageMarkerMCP); ok {
		return server != "" && p.Printed && p.Source == server
	}
	if p.Baseline {
		return false
	}
	switch p.Marker {
	case AgentPageMarkerConv + p.ConvID:
		return p.ConvID != ""
	case AgentPageMarkerAgent + p.AgentID:
		// An empty agent id is how a provider room's binding is built, and
		// must never be treated as an agent-held page.
		return len(p.AgentID) > 0 && (p.Printed || !p.AgentRan)
	}
	return !p.Readable && p.Printed
}

// agentPageListenerAddr reports whether a bound address answers over
// loopback: a loopback literal, or the unspecified address every
// interface shares.
func agentPageListenerAddr(addr string) bool {
	addr = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(addr)), "[")
	addr = strings.TrimSuffix(addr, "]")
	addr = strings.TrimSuffix(addr, ".")
	if addr == "" {
		return false
	}
	ip, err := netip.ParseAddr(addr)
	if err != nil {
		return false
	}
	return ip.IsLoopback() || ip.IsUnspecified()
}

// ListeningPort is one TCP port accepting connections on this host.
type ListeningPort struct {
	Port int
	// Addr is the bound address — "127.0.0.1", "0.0.0.0", "[::1]".
	Addr string
	// SocketID is the Linux procfs socket inode, or zero when the platform or row has no usable identity. It is meaningful only for the snapshot that returned it.
	SocketID uint64
}

// PortHolder is who holds a listening port.
type PortHolder struct {
	PID int
	// Marker is the holder's NUSASHELL_WORK value; meaningful only when
	// Readable.
	Marker string
	// Readable reports whether the holder's environment was read —
	// false for another user's process, a kernel socket, or a process
	// that exited mid-scan.
	Readable bool
}

// PortListeners is the host's listening-port table. The page watcher
// reads it; it never parses /proc or runs netstat itself. Holders is
// the expensive half — asked once per scan for the candidate sockets,
// never for a settled port.
type PortListeners interface {
	// Listen lists the TCP ports accepting connections now.
	Listen(ctx context.Context) ([]ListeningPort, error)
	// Holders answers the holders of each requested listener's socket,
	// keyed by ListeningPort.SocketID: every distinct PID holding that
	// socket, in ascending PID order. A listener with SocketID zero is
	// never a key, and a socket that no longer matches its snapshot row
	// is omitted. A socket with no findable holder is absent from the
	// map.
	Holders(ctx context.Context, listeners []ListeningPort) (map[uint64][]PortHolder, error)
}

// AgentPageWatch is one turn's page watch: the application feeds it the
// text of every tool result, drains the agent notes it earned before the
// room's next model call or prompt, and finishes it when the turn ends —
// a bounded tail still catches a server that starts listening late, and
// notes that arrive after the turn are handed to onLate for the room's
// next prompt.
type AgentPageWatch interface {
	// Started marks that a tool call began — a long call may print
	// nothing, so scanning begins here, not at the first result.
	Started()
	// Report feeds one tool result's text to the watch.
	Report(text string)
	// ReportMCP feeds one external MCP server's tool result text: the
	// URLs it prints carry the server's name as provenance, so a port
	// that server's own marker holds may open even when it was already
	// listening at the baseline.
	ReportMCP(server, text string)
	// ReportFile records one local file the turn produced or linked —
	// a path as written or absolute; the watch resolves and judges it
	// when the turn ends.
	ReportFile(path string)
	// TakeNotes drains the reminder bodies earned so far — each is the
	// exact sentence the agent reads, ready for the reminder envelope.
	TakeNotes() []string
	// Finish ends the turn's watch after a bounded tail; onLate receives
	// every note still undrained, once.
	Finish(onLate func(body string))
}

// agentPageWatchKey carries the turn's page watch on ctx, so a tool deep
// in the call stack can feed it without the job layer plumbing every
// result through by hand.
type agentPageWatchKey struct{}

// WithAgentPageWatch binds the watch on ctx.
func WithAgentPageWatch(ctx context.Context, w AgentPageWatch) context.Context {
	if w == nil {
		return ctx
	}
	return context.WithValue(ctx, agentPageWatchKey{}, w)
}

// AgentPageWatchFrom answers the turn's page watch, nil when the turn
// has none.
func AgentPageWatchFrom(ctx context.Context) AgentPageWatch {
	w, _ := ctx.Value(agentPageWatchKey{}).(AgentPageWatch)
	return w
}

// AgentPages is the browser use case's page-watching port: the job layer
// asks for a watch per qualifying turn and marks when an agent's turn
// runs, so a port that agent holds is judged against the turns of that
// agent alone.
type AgentPages interface {
	// WatchAgentPages starts a watch for the turn; nil when the feature
	// is off or the room does not qualify.
	WatchAgentPages(ctx context.Context, convID, agentID string) AgentPageWatch
	// BeginAgentPageTurn retires the conversation's registered page
	// watcher, if any: a new turn supersedes whatever the last one left
	// scanning. It never waits on the watch's scans, probes, or browser
	// work, and it runs for every turn origin — a turn that will not
	// watch still ends the previous watch's tail.
	BeginAgentPageTurn(convID string)
	// NoteAgentRun marks an agent turn's start and returns the function
	// that ends it.
	NoteAgentRun(agentID, convID string) func()
}

// agentPageFileLinkRe is a markdown link or image whose target may name
// a local file — the same shape the channel's outbound reader uses.
var agentPageFileLinkRe = regexp.MustCompile(`!?\[[^\]]{0,120}\]\(\s*([^()\n]+)\s*\)`)

// agentPageFileURIRe is a file:// URI as prose writes it.
var agentPageFileURIRe = regexp.MustCompile(`file:///[^\s)\]"'<>` + "`" + `]+`)

// agentPageRemoteRe names a link destination another host serves; a
// colon alone is not a scheme — "notes.txt:12" is a file with an editor
// position.
var agentPageRemoteRe = regexp.MustCompile(`(?i)^(?:https?|wss?|ftp|mailto|data|blob|javascript|tel|sms):`)

// ExtractAgentPageFileLinks answers the local-file candidates a reply
// links: markdown link targets that are not remote addresses, and
// file:// URIs as paths. Order is first-seen, duplicates dropped; the
// watcher resolves each against the room's folders itself.
func ExtractAgentPageFileLinks(text string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" || agentPageRemoteRe.MatchString(raw) || seen[raw] {
			return
		}
		seen[raw] = true
		out = append(out, raw)
	}
	for _, m := range agentPageFileLinkRe.FindAllStringSubmatch(text, -1) {
		add(m[1])
	}
	for _, m := range agentPageFileURIRe.FindAllString(text, -1) {
		add(strings.TrimPrefix(m, "file://"))
	}
	return out
}
