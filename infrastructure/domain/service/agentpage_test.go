package service

import (
	"reflect"
	"testing"
)

func TestExtractAgentPages(t *testing.T) {
	cases := []struct {
		name      string
		text      string
		wantURLs  []string
		wantPorts []int
		inner     []int
	}{
		{
			name:      "plain loopback url",
			text:      "Server running at http://127.0.0.1:8080/ — open it",
			wantURLs:  []string{"http://127.0.0.1:8080/"},
			wantPorts: []int{8080},
		},
		{
			name:      "localhost with path query fragment",
			text:      "listening: http://localhost:3000/app?x=1#top.",
			wantURLs:  []string{"http://localhost:3000/app?x=1#top"},
			wantPorts: []int{3000},
		},
		{
			name:      "unspecified bind address rewrites to loopback",
			text:      "Uvicorn running on http://0.0.0.0:8000",
			wantURLs:  []string{"http://127.0.0.1:8000"},
			wantPorts: []int{8000},
		},
		{
			name:      "ipv6 loopback",
			text:      "see http://[::1]:9000/docs",
			wantURLs:  []string{"http://[::1]:9000/docs"},
			wantPorts: []int{9000},
		},
		{
			name:      "http on form",
			text:      "Serving HTTP on 0.0.0.0 port 8000 (http://0.0.0.0:8000/) ...",
			wantURLs:  []string{"http://127.0.0.1:8000/"},
			wantPorts: []int{8000},
		},
		{
			name:      "https on form",
			text:      "Serving HTTPS on :: port 8443",
			wantURLs:  []string{"http://127.0.0.1:8443/"},
			wantPorts: []int{8443},
		},
		{
			name:     "non-loopback host ignored",
			text:     "deployed to https://example.com:8443/app and http://192.168.1.5:3000/x",
			wantURLs: nil,
		},
		{
			name:      "json api url is still a page candidate",
			text:      `{"url":"http://127.0.0.1:5000/api"}`,
			wantURLs:  []string{`http://127.0.0.1:5000/api`},
			wantPorts: []int{5000},
		},
		{
			name:      "quoted url keeps no quote",
			text:      `open "http://localhost:4000" now`,
			wantURLs:  []string{"http://localhost:4000"},
			wantPorts: []int{4000},
		},
		{
			name:      "trailing punctuation trimmed",
			text:      "try http://127.0.0.1:6000/path, then http://127.0.0.1:6001/x; done!",
			wantURLs:  []string{"http://127.0.0.1:6000/path", "http://127.0.0.1:6001/x"},
			wantPorts: []int{6000, 6001},
		},
		{
			name:      "ansi escapes stripped",
			text:      "\x1b[32mServer at\x1b[0m http://127.0.0.1:7000/\x1b[0m",
			wantURLs:  []string{"http://127.0.0.1:7000/"},
			wantPorts: []int{7000},
		},
		{
			name:     "redirect_uri inside another url is inner",
			text:     "authorize at https://app.example.com/login?redirect_uri=http://127.0.0.1:5111/callback&state=1",
			wantURLs: nil,
			inner:    []int{5111},
		},
		{
			name:     "percent encoded inner url",
			text:     "go to https://app.example.com/?next=http%3A%2F%2F127.0.0.1%3A5222%2Fcb",
			wantURLs: nil,
			inner:    []int{5222},
		},
		{
			name:     "bare redirect_uri assignment",
			text:     "redirect_uri=http://localhost:5333/cb will be called",
			wantURLs: nil,
			inner:    []int{5333},
		},
		{
			name:     "query param url is inner",
			text:     "sign-in continues at auth?next=http://127.0.0.1:5444/after",
			wantURLs: nil,
			inner:    []int{5444},
		},
		{
			name:     "ampersand param url is inner",
			text:     "login?x=1&url=http://127.0.0.1:5445/cb done",
			wantURLs: nil,
			inner:    []int{5445},
		},
		{
			name:      "slog-style url= in prose is a page",
			text:      `time=… level=info msg="listening" url=http://127.0.0.1:8080/`,
			wantURLs:  []string{"http://127.0.0.1:8080/"},
			wantPorts: []int{8080},
		},
		{
			name:      "equals sign in prose is a page",
			text:      "serving at addr=http://localhost:9001/here now",
			wantURLs:  []string{"http://localhost:9001/here"},
			wantPorts: []int{9001},
		},
		{
			name:      "other thread's url still extracts (holder decides)",
			text:      "http://127.0.0.1:8080/",
			wantURLs:  []string{"http://127.0.0.1:8080/"},
			wantPorts: []int{8080},
		},
		{
			name:      "same port different hosts both kept",
			text:      "alpha http://127.0.0.1:8080/a and beta http://127.0.0.2:8080/a-longer",
			wantURLs:  []string{"http://127.0.0.1:8080/a", "http://127.0.0.2:8080/a-longer"},
			wantPorts: []int{8080, 8080},
		},
		{
			name:      "same port different hosts reverse order",
			text:      "beta http://127.0.0.2:8080/a-longer and alpha http://127.0.0.1:8080/a",
			wantURLs:  []string{"http://127.0.0.2:8080/a-longer", "http://127.0.0.1:8080/a"},
			wantPorts: []int{8080, 8080},
		},
		{
			name:      "same host port two paths both kept",
			text:      "http://127.0.0.1:8080/a then http://127.0.0.1:8080/b",
			wantURLs:  []string{"http://127.0.0.1:8080/a", "http://127.0.0.1:8080/b"},
			wantPorts: []int{8080, 8080},
		},
		{
			name:      "exact duplicate url once",
			text:      "http://127.0.0.1:8080/a and again http://127.0.0.1:8080/a",
			wantURLs:  []string{"http://127.0.0.1:8080/a"},
			wantPorts: []int{8080},
		},
		{
			name:      "explicit url suppresses same-origin bare form",
			text:      "at http://127.0.0.1:8080/x — Serving HTTP on 127.0.0.1 port 8080",
			wantURLs:  []string{"http://127.0.0.1:8080/x"},
			wantPorts: []int{8080},
		},
		{
			name:      "bare form for other host on same port kept",
			text:      "at http://127.0.0.1:8080/x — Serving HTTP on 127.0.0.2 port 8080",
			wantURLs:  []string{"http://127.0.0.1:8080/x", "http://127.0.0.2:8080/"},
			wantPorts: []int{8080, 8080},
		},
		{
			name:      "wildcard explicit dedupes with loopback explicit",
			text:      "http://0.0.0.0:8080/ and http://127.0.0.1:8080/",
			wantURLs:  []string{"http://127.0.0.1:8080/"},
			wantPorts: []int{8080},
		},
		{
			name:      "wildcard bare suppressed by loopback explicit",
			text:      "at http://127.0.0.1:8080/ — Serving HTTP on 0.0.0.0 port 8080",
			wantURLs:  []string{"http://127.0.0.1:8080/"},
			wantPorts: []int{8080},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pages, inner := ExtractAgentPages(tc.text)
			var urls []string
			var ports []int
			for _, p := range pages {
				urls = append(urls, p.URL)
				ports = append(ports, p.Port)
			}
			if !reflect.DeepEqual(urls, tc.wantURLs) {
				t.Fatalf("urls = %v, want %v", urls, tc.wantURLs)
			}
			if !reflect.DeepEqual(ports, tc.wantPorts) {
				t.Fatalf("ports = %v, want %v", ports, tc.wantPorts)
			}
			if !reflect.DeepEqual(inner, tc.inner) {
				t.Fatalf("inner = %v, want %v", inner, tc.inner)
			}
		})
	}
}

func TestAgentPagePortMayShow(t *testing.T) {
	base := AgentPagePort{
		Addr: "127.0.0.1", Port: 8080, PID: 4242,
		ConvID: "c1", AgentID: "ag1", Printed: true, OwnPID: 1,
	}
	cases := []struct {
		name string
		mod  func(*AgentPagePort)
		want bool
	}{
		{"conv marker own thread", func(p *AgentPagePort) { p.Marker = "conv:c1"; p.Readable = true }, true},
		{"conv marker other thread", func(p *AgentPagePort) { p.Marker = "conv:c2"; p.Readable = true }, false},
		{"agent marker printed", func(p *AgentPagePort) { p.Marker = "agent:ag1"; p.Readable = true }, true},
		{"agent marker unprinted no other run", func(p *AgentPagePort) {
			p.Marker = "agent:ag1"
			p.Readable = true
			p.Printed = false
		}, true},
		{"agent marker unprinted other thread ran", func(p *AgentPagePort) {
			p.Marker = "agent:ag1"
			p.Readable = true
			p.Printed = false
			p.AgentRan = true
		}, false},
		{"agent marker other agent", func(p *AgentPagePort) { p.Marker = "agent:ag2"; p.Readable = true }, false},
		{"unreadable holder printed", func(p *AgentPagePort) { p.Marker = ""; p.Readable = false }, true},
		{"unreadable holder unprinted", func(p *AgentPagePort) { p.Marker = ""; p.Readable = false; p.Printed = false }, false},
		{"readable no marker printed", func(p *AgentPagePort) { p.Marker = ""; p.Readable = true }, false},
		{"inner port", func(p *AgentPagePort) { p.Marker = "conv:c1"; p.Readable = true; p.Inner = true }, false},
		{"debugger port 9229", func(p *AgentPagePort) { p.Port = 9229; p.Marker = "conv:c1"; p.Readable = true }, false},
		{"own pid", func(p *AgentPagePort) { p.PID = 1; p.OwnPID = 1; p.Marker = "conv:c1"; p.Readable = true }, false},
		{"lan bind addr", func(p *AgentPagePort) { p.Addr = "192.168.1.5"; p.Marker = "conv:c1"; p.Readable = true }, false},
		{"unspecified bind addr", func(p *AgentPagePort) { p.Addr = "0.0.0.0"; p.Marker = "conv:c1"; p.Readable = true }, true},
		{"ipv6 unspecified", func(p *AgentPagePort) { p.Addr = "::"; p.Marker = "conv:c1"; p.Readable = true }, true},
		{"provider room agent marker", func(p *AgentPagePort) {
			p.AgentID = ""
			p.Marker = "agent:ag1"
			p.Readable = true
		}, false},
		{"mcp marker own print at baseline", func(p *AgentPagePort) {
			p.Marker = "mcp:docs"
			p.Source = "docs"
			p.Baseline = true
			p.Readable = true
		}, true},
		{"mcp marker own print fresh", func(p *AgentPagePort) {
			p.Marker = "mcp:docs"
			p.Source = "docs"
			p.Readable = true
		}, true},
		{"mcp marker other server printed", func(p *AgentPagePort) {
			p.Marker = "mcp:docs"
			p.Source = "other"
			p.Readable = true
		}, false},
		{"mcp marker ordinary print", func(p *AgentPagePort) {
			p.Marker = "mcp:docs"
			p.Source = ""
			p.Readable = true
		}, false},
		{"mcp marker unprinted", func(p *AgentPagePort) {
			p.Marker = "mcp:docs"
			p.Source = "docs"
			p.Printed = false
			p.Readable = true
		}, false},
		{"mcp marker nameless", func(p *AgentPagePort) {
			p.Marker = "mcp:"
			p.Source = ""
			p.Readable = true
		}, false},
		{"baseline conv marker", func(p *AgentPagePort) {
			p.Marker = "conv:c1"
			p.Readable = true
			p.Baseline = true
		}, false},
		{"baseline unreadable holder", func(p *AgentPagePort) {
			p.Marker = ""
			p.Readable = false
			p.Baseline = true
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := base
			tc.mod(&p)
			if got := p.MayShow(); got != tc.want {
				t.Fatalf("MayShow = %v, want %v", got, tc.want)
			}
		})
	}
}
