package entity

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// The activity projection: one bounded line per stored call, with the verb the
// call carries, derived on read — never the input verbatim and never anything
// credential-shaped. Each case logs its real output so the table doubles as
// the contract's sample set.
func TestToolCallActivity(t *testing.T) {
	cases := []struct {
		name string
		call ToolCall
		want string
	}{
		{
			name: "exec uses the model's description as it is",
			call: callWith(t, "exec", `{"description":"Run the control package tests","command":"go test ./application/control/"}`, enum.TooltypeOrigin),
			want: "Run the control package tests",
		},
		{
			name: "exec without a description reads its command with a verb",
			call: callWith(t, "exec", `{"command":"go test ./application/control/"}`, enum.TooltypeOrigin),
			want: "Ran go test ./application/control/",
		},
		{
			name: "exec_session without a description reads its command",
			call: callWith(t, "exec_session", `{"command":"npm run dev -- --port 3000"}`, enum.TooltypeOrigin),
			want: "Ran npm run dev -- --port 3000",
		},
		{
			name: "a multiline command keeps only its first line",
			call: callWith(t, "exec", `{"command":"cd /srv/app\nexport FOO=bar\ngo build ./..."}`, enum.TooltypeOrigin),
			want: "Ran cd /srv/app…",
		},
		{
			name: "stdin is never the description",
			call: callWith(t, "exec", `{"stdin":"hunter2\n"}`, enum.TooltypeOrigin),
			want: "exec",
		},
		{
			name: "a credential-named assignment is not projected at all",
			call: callWith(t, "exec", `{"command":"API_KEY=abc OTHER=1 go test ./..."}`, enum.TooltypeOrigin),
			want: "exec",
		},
		{
			name: "a single-quoted assignment value is not left half-stripped",
			call: callWith(t, "exec", `{"command":"API_KEY='abc def' go test ./..."}`, enum.TooltypeOrigin),
			want: "exec",
		},
		{
			name: "a double-quoted assignment value is not left half-stripped",
			call: callWith(t, "exec", `{"command":"API_KEY=\"abc def\" go test ./..."}`, enum.TooltypeOrigin),
			want: "exec",
		},
		{
			name: "a harmless quoted assignment is stripped whole",
			call: callWith(t, "exec", `{"command":"X='a b' go test ./..."}`, enum.TooltypeOrigin),
			want: "Ran go test ./...",
		},
		{
			name: "an escaped quote the strip cannot consume falls back to the name",
			call: callWith(t, "exec", `{"command":"X=\"a\\\"b\" go test"}`, enum.TooltypeOrigin),
			want: "exec",
		},
		{
			name: "a plain flag assignment is stripped",
			call: callWith(t, "exec", `{"command":"GOFLAGS=-count=1 go test ./..."}`, enum.TooltypeOrigin),
			want: "Ran go test ./...",
		},
		{
			name: "a credential-looking header falls back to the name",
			call: callWith(t, "exec", `{"command":"curl -H \"Authorization: Bearer x\" https://example.test"}`, enum.TooltypeOrigin),
			want: "exec",
		},
		{
			name: "a key-shaped token falls back to the name",
			call: callWith(t, "exec", `{"command":"curl https://api.test -d sk-live-ABCDEFGH12345"}`, enum.TooltypeOrigin),
			want: "exec",
		},
		{
			name: "a 500-rune command is bounded to 120 runes with an ellipsis",
			call: callWith(t, "exec", `{"command":"`+strings.Repeat("a", 500)+`"}`, enum.TooltypeOrigin),
			want: "Ran " + strings.Repeat("a", ToolActivityMax-len("Ran ")-1) + "…",
		},
		{
			name: "tabs and escape sequences collapse into single spaces",
			// \u0009 (tab) and \u001b (escape) are JSON escapes, so the stored
			// input really carries control characters.
			call: callWith(t, "exec", `{"command":"echo\u0009\u001b a"}`, enum.TooltypeOrigin),
			want: "Ran echo a",
		},
		{
			name: "read_file reads its path",
			call: callWith(t, "read_file", `{"path":"infrastructure/domain/entity/toolactivity.go"}`, enum.TooltypeOrigin),
			want: "Read infrastructure/domain/entity/toolactivity.go",
		},
		{
			name: "read_media reads its path",
			call: callWith(t, "read_media", `{"path":"/tmp/shot.png"}`, enum.TooltypeOrigin),
			want: "Read /tmp/shot.png",
		},
		{
			name: "write_file names what it wrote",
			call: callWith(t, "write_file", `{"path":"/tmp/out.txt","content":"x"}`, enum.TooltypeOrigin),
			want: "Wrote /tmp/out.txt",
		},
		{
			name: "apply_patch names what it edited",
			call: callWith(t, "apply_patch", `{"path":"docs/api/contract.md"}`, enum.TooltypeOrigin),
			want: "Edited docs/api/contract.md",
		},
		{
			name: "search reads its pattern first",
			call: callWith(t, "search", `{"pattern":"ToolActivity","glob":"*.go"}`, enum.TooltypeOrigin),
			want: "Searched ToolActivity",
		},
		{
			name: "search falls back to its glob",
			call: callWith(t, "search", `{"glob":"**/*.go"}`, enum.TooltypeOrigin),
			want: "Searched **/*.go",
		},
		{
			name: "web_search names the web it searched",
			call: callWith(t, "web_search", `{"query":"acp session/update title"}`, enum.TooltypeOrigin),
			want: "Searched web acp session/update title",
		},
		{
			name: "web_search_media names the media it searched",
			call: callWith(t, "web_search_media", `{"query":"surreal cat photos"}`, enum.TooltypeOrigin),
			want: "Searched media surreal cat photos",
		},
		{
			name: "web_search_products names the products it searched",
			call: callWith(t, "web_search_products", `{"query":"mechanical keyboard"}`, enum.TooltypeOrigin),
			want: "Searched products mechanical keyboard",
		},
		{
			name: "web_search_places names the places it searched",
			call: callWith(t, "web_search_places", `{"query":"coffee in bandung"}`, enum.TooltypeOrigin),
			want: "Searched places coffee in bandung",
		},
		{
			name: "web_fetch names the url it fetched",
			call: callWith(t, "web_fetch", `{"url":"https://agentclientprotocol.com/protocol"}`, enum.TooltypeOrigin),
			want: "Fetched https://agentclientprotocol.com/protocol",
		},
		{
			name: "read_skill names the skill it read",
			call: callWith(t, "read_skill", `{"name":"coding-workflow"}`, enum.TooltypeOrigin),
			want: "Read skill coding-workflow",
		},
		{
			name: "an external MCP tool reads as its identity",
			call: callWith(t, "github_create_issue", `{"title":"Fix login","body":"…"}`, enum.TooltypeOrigin),
			want: "github_create_issue",
		},
		{
			name: "input that is not an object reads as the tool name",
			call: callWith(t, "read_file", `not json`, enum.TooltypeOrigin),
			want: "read_file",
		},
		{
			name: "a delegated title says what the agent did",
			call: titled(t, callWith(t, "read", `{"file_path":"/a/b.go"}`, enum.TooltypeDelegated), "Edited /a/b.go"),
			want: "Edited /a/b.go",
		},
		{
			name: "a generic delegated title defers to the input, with the kind's verb",
			call: titled(t, callWith(t, "read", `{"file_path":"/x/y.go"}`, enum.TooltypeDelegated), "Read file"),
			want: "Read /x/y.go",
		},
		{
			name: "a generic delegated title with no input is all there is",
			call: titled(t, callWith(t, "read", `{}`, enum.TooltypeDelegated), "Read file"),
			want: "Read file",
		},
		{
			name: "a specific execute title reads as it is",
			call: titled(t, callWith(t, "execute", `{"command":"go test ./..."}`, enum.TooltypeDelegated), "Ran go test ./... (18.2s)"),
			want: "Ran go test ./... (18.2s)",
		},
		{
			name: "an ACP execute kind with a generic title reads its command",
			call: titled(t, callWith(t, "execute", `{"command":"go test ./..."}`, enum.TooltypeDelegated), "Run command"),
			want: "Ran go test ./...",
		},
		{
			name: "an ACP delete kind names the path",
			call: titled(t, callWith(t, "delete", `{"path":"/tmp/x"}`, enum.TooltypeDelegated), "Delete file"),
			want: "Deleted /tmp/x",
		},
		{
			name: "an ACP move kind names the path",
			call: titled(t, callWith(t, "move", `{"path":"/tmp/x"}`, enum.TooltypeDelegated), "Move file"),
			want: "Moved /tmp/x",
		},
		{
			name: "an ACP fetch kind names the url",
			call: titled(t, callWith(t, "fetch", `{"url":"https://example.test/a"}`, enum.TooltypeDelegated), "Fetch page"),
			want: "Fetched https://example.test/a",
		},
		{
			name: "an ACP search kind names the pattern",
			call: titled(t, callWith(t, "search", `{"pattern":"TODO"}`, enum.TooltypeDelegated), "Search files"),
			want: "Searched TODO",
		},
		{
			name: "a path on a kind that is not read stays bare",
			call: titled(t, callWith(t, "edit", `{"path":"/x/y.go"}`, enum.TooltypeDelegated), "Apply change"),
			want: "Edited /x/y.go",
		},
		{
			name: "an unknown delegated name with a path stays a bare path",
			call: titled(t, callWith(t, "patch", `{"path":"/x/y.go"}`, enum.TooltypeDelegated), "Change file"),
			want: "/x/y.go",
		},
		{
			name: "a legacy delegated record keeps its title in the name",
			call: callWith(t, "Ran grep", `{"pattern":"foo"}`, enum.TooltypeDelegated),
			want: "Searched foo",
		},
		{
			// The ACP machine name and the ACP kind together read like the API
			// tool of the same name: same verb, same target.
			name: "an ACP read_file with its kind reads like the API tool",
			call: kinded(t, titled(t, callWith(t, "read_file", `{"path":"/x.go"}`, enum.TooltypeDelegated), "Read file"), "read"),
			want: "Read /x.go",
		},
		{
			name: "an ACP read_file without a stored kind reads from its name",
			call: titled(t, callWith(t, "read_file", `{"path":"/x.go"}`, enum.TooltypeDelegated), "Read file"),
			want: "Read /x.go",
		},
		{
			// An agent that echoes its identity into the title is not writing
			// prose: the argument is what the call touched.
			name: "an identity-echoing title defers to the argument",
			call: kinded(t, titled(t, callWith(t, "read_file", `{"path":"/x.go"}`, enum.TooltypeDelegated), "read_file /x.go"), "read"),
			want: "Read /x.go",
		},
		{
			name: "a specific title is kept even when a kind is stored",
			call: kinded(t, titled(t, callWith(t, "read", `{"path":"/a/b.go"}`, enum.TooltypeDelegated), "Edited /a/b.go"), "edit"),
			want: "Edited /a/b.go",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.call.Activity()
			t.Logf("Activity() = %q", got)
			if got != tc.want {
				t.Fatalf("Activity() = %q, want %q", got, tc.want)
			}
			if n := utf8.RuneCountInString(got); n > ToolActivityMax {
				t.Fatalf("Activity() is %d runes, over the %d cap: %q", n, ToolActivityMax, got)
			}
		})
	}
}

// The bound counts the verb too: a prefixed description that has to be cut is
// still exactly ToolActivityMax runes, and still ends with the ellipsis.
func TestToolCallActivityBoundIncludesTheVerb(t *testing.T) {
	for _, tc := range []struct {
		name string
		call ToolCall
		verb string
	}{
		{"exec", callWith(t, "exec", `{"command":"`+strings.Repeat("x", 400)+`"}`, enum.TooltypeOrigin), "Ran "},
		// A first line exactly at the cap with a second line under it: the
		// ellipsis comes out of the line, it is never added past the cap.
		{"multiline at the cap", callWith(t, "exec", `{"command":"`+strings.Repeat("a", ToolActivityMax-len("Ran "))+`\nsecond"}`, enum.TooltypeOrigin), "Ran "},
		{"read_file", callWith(t, "read_file", `{"path":"/`+strings.Repeat("y", 400)+`"}`, enum.TooltypeOrigin), "Read "},
		{"web_search", callWith(t, "web_search", `{"query":"`+strings.Repeat("z", 400)+`"}`, enum.TooltypeOrigin), "Searched web "},
		{"web_search_media", callWith(t, "web_search_media", `{"query":"`+strings.Repeat("z", 400)+`"}`, enum.TooltypeOrigin), "Searched media "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.call.Activity()
			if n := utf8.RuneCountInString(got); n != ToolActivityMax {
				t.Fatalf("Activity() is %d runes, want exactly %d: %q", n, ToolActivityMax, got)
			}
			if !strings.HasPrefix(got, tc.verb) || !strings.HasSuffix(got, "…") {
				t.Fatalf("Activity() = %q, want the verb %q kept and a trailing ellipsis", got, tc.verb)
			}
		})
	}
}

// A stored kind is display metadata too: set and read back, never the name.
func TestToolCallKind(t *testing.T) {
	tc := callWith(t, "read_file", `{"path":"/x"}`, enum.TooltypeDelegated)
	if tc.Kind() != "" {
		t.Fatalf("a fresh call has kind %q", tc.Kind())
	}
	tc.SetKind("read")
	if tc.Kind() != "read" || tc.Name() != "read_file" {
		t.Fatalf("kind = %q, name = %q", tc.Kind(), tc.Name())
	}
}

// A write_file's file body is never materialized by the projection: only the
// path it names is decoded.
func TestToolCallActivityIgnoresABulkField(t *testing.T) {
	body := strings.Repeat("x", 1<<20)
	tc := callWith(t, "write_file", `{"content":"`+body+`","path":"/x"}`, enum.TooltypeOrigin)
	if got := tc.Activity(); got != "Wrote /x" {
		t.Fatalf("Activity() = %q, want the path only", got)
	}
}

// A stored title comes back on hydration and is not the call's identity.
func TestToolCallTitle(t *testing.T) {
	tc := callWith(t, "read", `{"path":"/x"}`, enum.TooltypeDelegated)
	if tc.Title() != "" {
		t.Fatalf("a fresh call has title %q", tc.Title())
	}
	tc.SetTitle("Read file")
	if tc.Title() != "Read file" || tc.Name() != "read" {
		t.Fatalf("title = %q, name = %q", tc.Title(), tc.Name())
	}
}

func callWith(t *testing.T, name, input string, tt enum.Tooltype) ToolCall {
	t.Helper()
	tc, err := NewToolCall("call-1", name, input, tt)
	if err != nil {
		t.Fatalf("NewToolCall(%q): %v", name, err)
	}
	return tc
}

func titled(t *testing.T, tc ToolCall, title string) ToolCall {
	t.Helper()
	tc.SetTitle(title)
	return tc
}

func kinded(t *testing.T, tc ToolCall, kind string) ToolCall {
	t.Helper()
	tc.SetKind(kind)
	return tc
}
