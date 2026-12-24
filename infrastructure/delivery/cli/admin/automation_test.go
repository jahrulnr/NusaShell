package admin

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func runAutomation(t *testing.T, srv *httptest.Server, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	args = append(args, "--addr", strings.TrimPrefix(srv.URL, "http://"))
	code := Automation(args, &out, &errb)
	return code, out.String(), errb.String()
}

func TestAutomationAdd(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &fakeServer{reply: `{"id":"a1","name":"nightly"}`}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, _, errOut := runAutomation(t, srv, "add",
		"--name", "nightly", "--prompt", "summarize", "--provider", "gw", "--model", "m1",
		"--cron", "0 9 * * *", "--tz", "Asia/Jakarta", "--thread", "same", "--project", "p1",
		"--notify-channel", "whatsapp", "--notify-target", "123@g.us", "--enabled=false")
	if code != 0 {
		t.Fatalf("add: %d %q", code, errOut)
	}
	if f.method != "POST" || f.path != "/api/automations" {
		t.Fatalf("add: %s %s", f.method, f.path)
	}
	want := map[string]any{"name": "nightly", "prompt": "summarize", "providerId": "gw", "modelId": "m1",
		"schedule": "cron", "cron": "0 9 * * *", "timezone": "Asia/Jakarta", "thread": "same", "projectId": "p1",
		"notify": map[string]any{"channel": "whatsapp", "chatId": "123@g.us"}, "enabled": false}
	if got, _ := json.Marshal(f.body); string(got) != string(must(json.Marshal(want))) {
		t.Fatalf("add body = %s", got)
	}

	// An agent runtime sends agentId alone; --at in --tz's zone reads local time.
	code, _, errOut = runAutomation(t, srv, "add", "--name", "n", "--prompt", "p",
		"--agent", "codex", "--at", "2026-12-05T09:30", "--tz", "Asia/Jakarta")
	if code != 0 {
		t.Fatalf("add agent: %d %q", code, errOut)
	}
	if f.body["agentId"] != "codex" || f.body["providerId"] != nil || f.body["schedule"] != "once" ||
		f.body["runAt"] != "2026-12-05T09:30:00+07:00" {
		t.Fatalf("add agent body = %v", f.body)
	}

	// A local --at without --tz reads the server's zone from the list reply.
	f.reply = `{"data":[],"timezone":"Asia/Jakarta"}`
	code, _, errOut = runAutomation(t, srv, "add", "--name", "n", "--prompt", "p",
		"--provider", "gw", "--model", "m", "--at", "2026-12-05T09:30")
	if code != 0 {
		t.Fatalf("add at: %d %q", code, errOut)
	}
	if f.body["runAt"] != "2026-12-05T09:30:00+07:00" {
		t.Fatalf("add at body = %v", f.body)
	}
}

func TestAutomationAddUsageErrors(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &fakeServer{reply: `{}`}
	srv := httptest.NewServer(f)
	defer srv.Close()

	for _, args := range [][]string{
		{"add", "--prompt", "p", "--provider", "gw", "--model", "m", "--cron", "* * * * *"},                    // no name
		{"add", "--name", "n", "--provider", "gw", "--model", "m", "--cron", "* * * * *"},                      // no prompt
		{"add", "--name", "n", "--prompt", "p", "--cron", "* * * * *"},                                         // no runtime
		{"add", "--name", "n", "--prompt", "p", "--agent", "a", "--provider", "g", "--cron", "x"},              // both runtimes
		{"add", "--name", "n", "--prompt", "p", "--provider", "gw", "--cron", "x"},                             // no model
		{"add", "--name", "n", "--prompt", "p", "--provider", "gw", "--model", "m"},                            // no schedule
		{"add", "--name", "n", "--prompt", "p", "--agent", "a", "--cron", "x", "--at", "t"},                    // two schedules
		{"add", "--name", "n", "--prompt", "p", "--agent", "a", "--cron", "x", "--tz", "Mars/Olympus"},         // bad zone
		{"add", "--name", "n", "--prompt", "p", "--agent", "a", "--cron", "x", "--notify-channel", "whatsapp"}, // half notify
	} {
		if code, _, _ := runAutomation(t, srv, args...); code != 2 {
			t.Fatalf("add %v: want exit 2, got %d", args, code)
		}
	}
}

func TestAutomationSetMergesOntoCurrent(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	current := `{"id":"a1","name":"old","prompt":"old prompt","agentId":"bot","schedule":"cron","cron":"0 9 * * *",` +
		`"timezone":"Asia/Jakarta","thread":"new","expiresAt":"2027-01-01T00:00:00+07:00","enabled":true,` +
		`"notify":{"channel":"whatsapp","chatId":"1@g.us","thread":"t"},` +
		`"createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-11-01T00:00:00Z"}`
	f := &fakeServer{reply: current}
	srv := httptest.NewServer(f)
	defer srv.Close()

	// Only the given flags change; updatedAt rides along as the conflict token.
	code, _, errOut := runAutomation(t, srv, "set", "a1", "--name", "new")
	if code != 0 {
		t.Fatalf("set: %d %q", code, errOut)
	}
	if f.method != "PUT" || f.path != "/api/automations/a1" {
		t.Fatalf("set: %s %s", f.method, f.path)
	}
	want := map[string]any{"name": "new", "prompt": "old prompt", "agentId": "bot", "schedule": "cron",
		"cron": "0 9 * * *", "timezone": "Asia/Jakarta", "thread": "new", "enabled": true,
		"expiresAt": "2027-01-01T00:00:00+07:00",
		"notify":    map[string]any{"channel": "whatsapp", "chatId": "1@g.us", "thread": "t"},
		"updatedAt": "2026-11-01T00:00:00Z"}
	if got, _ := json.Marshal(f.body); string(got) != string(must(json.Marshal(want))) {
		t.Fatalf("set body = %s", got)
	}

	// --at reads in the automation's own zone and turns the schedule once.
	code, _, errOut = runAutomation(t, srv, "set", "a1", "--at", "2026-12-05T09:30")
	if code != 0 {
		t.Fatalf("set at: %d %q", code, errOut)
	}
	if f.path != "/api/automations/a1" || f.body["schedule"] != "once" || f.body["runAt"] != "2026-12-05T09:30:00+07:00" {
		t.Fatalf("set at body = %v", f.body)
	}

	// A provider route replaces the agent; expires "" clears; notify "" clears.
	code, _, errOut = runAutomation(t, srv, "set", "a1", "--provider", "gw", "--model", "openrouter/auto",
		"--expires", "", "--notify-channel", "")
	if code != 0 {
		t.Fatalf("set provider: %d %q", code, errOut)
	}
	if f.body["agentId"] != "" || f.body["providerId"] != "gw" || f.body["modelId"] != "openrouter/auto" {
		t.Fatalf("set provider body = %v", f.body)
	}
	if v, ok := f.body["expiresAt"]; !ok || v != nil {
		t.Fatalf("expiresAt = %v (want explicit null)", f.body["expiresAt"])
	}
	if v, ok := f.body["notify"]; !ok || v != nil {
		t.Fatalf("notify = %v (want explicit null)", f.body["notify"])
	}

	if code, _, _ := runAutomation(t, srv, "set", "a1"); code != 2 {
		t.Fatal("set without flags must be a usage error")
	}
	if code, _, _ := runAutomation(t, srv, "set", "a1", "--thread", "forever"); code != 2 {
		t.Fatal("a bad --thread must be a usage error")
	}
	// Conflicting runtimes and bad zones fail before the server is called.
	if code, _, _ := runAutomation(t, srv, "set", "a1", "--agent", "x", "--provider", "gw"); code != 2 {
		t.Fatal("set with --agent and --provider must be a usage error")
	}
	if code, _, _ := runAutomation(t, srv, "set", "a1", "--tz", "Mars/Olympus"); code != 2 {
		t.Fatal("a bad --tz must be a usage error")
	}
}

func TestAutomationOps(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &fakeServer{reply: `{"id":"a1"}`}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, out, _ := runAutomation(t, srv, "pause", "a1")
	if code != 0 || f.method != "PATCH" || f.path != "/api/automations/a1" || f.body["enabled"] != false ||
		!strings.Contains(out, "paused automation a1") {
		t.Fatalf("pause: %d %q %s %s %v", code, out, f.method, f.path, f.body)
	}
	code, out, _ = runAutomation(t, srv, "resume", "a1")
	if code != 0 || f.body["enabled"] != true || !strings.Contains(out, "resumed automation a1") {
		t.Fatalf("resume: %d %q %v", code, out, f.body)
	}
	code, out, _ = runAutomation(t, srv, "remove", "a1")
	if code != 0 || f.method != "DELETE" || !strings.Contains(out, "removed automation a1") {
		t.Fatalf("remove: %d %q %s", code, out, f.method)
	}
	code, _, _ = runAutomation(t, srv, "get", "a1")
	if code != 0 || f.method != "GET" || f.path != "/api/automations/a1" {
		t.Fatalf("get: %d %s %s", code, f.method, f.path)
	}

	f.reply = `{"id":"r9","scheduledAt":"2026-11-24T09:00:00Z","startedAt":"2026-11-24T09:00:01Z","status":"running"}`
	code, out, _ = runAutomation(t, srv, "run", "a1")
	if code != 0 || f.method != "POST" || f.path != "/api/automations/a1/runs" || !strings.Contains(out, "run r9 running") {
		t.Fatalf("run: %d %q %s %s", code, out, f.method, f.path)
	}

	f.reply = `{"data":[{"id":"r9","scheduledAt":"2026-11-24T09:00:00Z","status":"completed","note":"","conversationId":"c1"}]}`
	code, out, _ = runAutomation(t, srv, "history", "a1")
	if code != 0 || f.method != "GET" || f.path != "/api/automations/a1/runs" ||
		!strings.Contains(out, "r9") || !strings.Contains(out, "completed") || !strings.Contains(out, "c1") {
		t.Fatalf("history: %d %q %s %s", code, out, f.method, f.path)
	}
	f.reply = `{"data":[]}`
	code, out, _ = runAutomation(t, srv, "history", "a1")
	if code != 0 || !strings.Contains(out, "no runs") {
		t.Fatalf("empty history: %d %q", code, out)
	}

	f.status = 404
	code, _, errOut := runAutomation(t, srv, "get", "nope")
	if code != 1 || !strings.Contains(errOut, "WhatsApp is not connected") {
		t.Fatalf("server problem: %d %q", code, errOut)
	}
}

func TestAutomationList(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &fakeServer{reply: `{"data":[{"id":"a1","name":"nightly","enabled":true,"schedule":"cron","cron":"0 9 * * *",` +
		`"timezone":"Asia/Jakarta","nextRunAt":"2026-11-25T09:00:00+07:00"},` +
		`{"id":"a2","name":"once","enabled":false,"schedule":"once","runAt":"2026-12-01T09:00:00Z","timezone":"UTC"}],` +
		`"timezone":"Asia/Jakarta"}`}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, out, errOut := runAutomation(t, srv, "list")
	if code != 0 {
		t.Fatalf("list: %d %q", code, errOut)
	}
	for _, want := range []string{"a1", "nightly", "cron 0 9 * * *", "(Asia/Jakarta)", "2026-11-25T09:00:00+07:00", "a2", "once", "-"} {
		if !strings.Contains(out, want) {
			t.Fatalf("list output missing %q:\n%s", want, out)
		}
	}
	code, out, _ = runAutomation(t, srv, "list", "--json")
	if code != 0 || !strings.Contains(out, `"data":[`) || !strings.Contains(out, `"id":"a1"`) ||
		!strings.Contains(out, `"timezone":"Asia/Jakarta"`) {
		t.Fatalf("list --json: %d %q", code, out)
	}
}

func TestAutomationCommandErrors(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &fakeServer{reply: `{}`}
	srv := httptest.NewServer(f)
	defer srv.Close()

	if code, _, _ := runAutomation(t, srv); code != 2 {
		t.Fatal("no command must be a usage error")
	}
	if code, _, _ := runAutomation(t, srv, "frobnicate"); code != 2 {
		t.Fatal("unknown command must be a usage error")
	}
	if code, _, _ := runAutomation(t, srv, "pause"); code != 2 {
		t.Fatal("pause without id must be a usage error")
	}
	if code, _, _ := runAutomation(t, srv, "get", "a1", "extra"); code != 2 {
		t.Fatal("unexpected positional must be a usage error")
	}
}

func TestAutomationAddWebhook(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &fakeServer{reply: `{"id":"au_1"}`}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, _, errOut := runAutomation(t, srv, "add", "--name", "hook", "--prompt", "handle", "--agent", "a1",
		"--webhook", "--events", "pull_request.opened, push")
	if code != 0 {
		t.Fatalf("add webhook: %d %q", code, errOut)
	}
	if f.body["schedule"] != "webhook" {
		t.Fatalf("body = %v", f.body)
	}
	events, _ := f.body["events"].([]any)
	if len(events) != 2 || events[0] != "pull_request.opened" || events[1] != "push" {
		t.Fatalf("events = %v body=%v", f.body["events"], f.body)
	}
}

func TestAutomationWebhookFlagUsageErrors(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &fakeServer{reply: `{}`}
	srv := httptest.NewServer(f)
	defer srv.Close()
	for _, args := range [][]string{
		{"add", "--name", "x", "--prompt", "p", "--agent", "a1", "--cron", "* * * * *", "--webhook"},
		{"add", "--name", "x", "--prompt", "p", "--agent", "a1", "--cron", "* * * * *", "--events", "push"},
	} {
		if code, _, _ := runAutomation(t, srv, args...); code != 2 {
			t.Fatalf("%v code = %d", args, code)
		}
	}
}

func TestAutomationSetCarriesAndChangesEvents(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &fakeServer{reply: `{"schedule":"webhook","events":["push"],"timezone":"UTC","enabled":true}`}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, _, errOut := runAutomation(t, srv, "set", "au_1", "--events", "pull_request.opened")
	if code != 0 {
		t.Fatalf("set events: %d %q", code, errOut)
	}
	events, _ := f.body["events"].([]any)
	if len(events) != 1 || events[0] != "pull_request.opened" {
		t.Fatalf("set body = %v", f.body)
	}

	// Switching to a clock schedule clears the webhook-only filter.
	code, _, errOut = runAutomation(t, srv, "set", "au_1", "--cron", "0 9 * * *")
	if code != 0 {
		t.Fatalf("set cron: %d %q", code, errOut)
	}
	events, _ = f.body["events"].([]any)
	if len(events) != 0 {
		t.Fatalf("set cron body = %v", f.body)
	}
}

func TestAutomationListShowsWebhookEvents(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &fakeServer{reply: `{"data":[{"id":"au_1","name":"hook","schedule":"webhook","events":["push","pull_request.opened"],"enabled":true}]}`}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, out, errOut := runAutomation(t, srv, "list")
	if code != 0 {
		t.Fatalf("list: %d %q", code, errOut)
	}
	if !strings.Contains(out, "webhook [push,pull_request.opened]") {
		t.Fatalf("out = %s", out)
	}
}

func TestAutomationWebhookSecretCommand(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &fakeServer{reply: `{"secret":"abc123"}`}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, out, errOut := runAutomation(t, srv, "webhook", "au_1")
	if code != 0 {
		t.Fatalf("webhook: %d %q", code, errOut)
	}
	if f.method != "GET" || f.path != "/api/automations/au_1/webhook-secret" {
		t.Fatalf("%s %s", f.method, f.path)
	}
	if out != "hook: /api/hooks/au_1\nsecret: abc123\n" {
		t.Fatalf("out = %q", out)
	}

	code, _, errOut = runAutomation(t, srv, "webhook", "au_1", "--rotate")
	if code != 0 {
		t.Fatalf("rotate: %d %q", code, errOut)
	}
	if f.method != "POST" {
		t.Fatalf("rotate method = %s", f.method)
	}
}

func TestAutomationFusionFlag(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &fakeServer{reply: `{"id":"a1","name":"n"}`}
	srv := httptest.NewServer(f)
	defer srv.Close()

	// add emits fusionId alone — no explicit runtime keys.
	code, _, errOut := runAutomation(t, srv, "add",
		"--name", "n", "--prompt", "p", "--fusion", "fus_1", "--cron", "0 9 * * *")
	if code != 0 {
		t.Fatalf("add fusion: %d %q", code, errOut)
	}
	if f.body["fusionId"] != "fus_1" || f.body["agentId"] != nil || f.body["providerId"] != nil || f.body["modelId"] != nil {
		t.Fatalf("add fusion body = %v", f.body)
	}

	// Mixed runtime flags fail before dialing, naming both flags.
	for _, args := range [][]string{
		{"add", "--name", "n", "--prompt", "p", "--fusion", "f", "--agent", "a", "--cron", "x"},
		{"add", "--name", "n", "--prompt", "p", "--fusion", "f", "--provider", "g", "--cron", "x"},
		{"add", "--name", "n", "--prompt", "p", "--fusion", "f", "--model", "m", "--cron", "x"},
		{"set", "a1", "--fusion", "f", "--agent", "a"},
	} {
		if code, _, _ := runAutomation(t, srv, args...); code != 2 {
			t.Fatalf("%v: want exit 2, got %d", args, code)
		}
	}

	// set --fusion replaces an agent runtime and clears the explicit picks.
	current := `{"id":"a1","name":"n","prompt":"p","agentId":"bot","schedule":"cron","cron":"0 9 * * *",` +
		`"timezone":"UTC","thread":"new","enabled":true,"updatedAt":"2026-11-01T00:00:00Z"}`
	f.reply = current
	code, _, errOut = runAutomation(t, srv, "set", "a1", "--fusion", "fus_2")
	if code != 0 {
		t.Fatalf("set fusion: %d %q", code, errOut)
	}
	if f.body["fusionId"] != "fus_2" || f.body["agentId"] != "" || f.body["providerId"] != "" || f.body["modelId"] != "" {
		t.Fatalf("set fusion body = %v", f.body)
	}

	// set --agent clears fusionId; an unrelated flag keeps it.
	current = `{"id":"a1","name":"n","prompt":"p","fusionId":"fus_2","schedule":"cron","cron":"0 9 * * *",` +
		`"timezone":"UTC","thread":"new","enabled":true,"updatedAt":"2026-11-01T00:00:00Z"}`
	f.reply = current
	code, _, errOut = runAutomation(t, srv, "set", "a1", "--agent", "bot")
	if code != 0 {
		t.Fatalf("set agent: %d %q", code, errOut)
	}
	if f.body["agentId"] != "bot" || f.body["fusionId"] != "" {
		t.Fatalf("set agent body = %v", f.body)
	}
	f.reply = current
	code, _, errOut = runAutomation(t, srv, "set", "a1", "--name", "renamed")
	if code != 0 {
		t.Fatalf("set name: %d %q", code, errOut)
	}
	if f.body["fusionId"] != "fus_2" {
		t.Fatalf("unrelated edit dropped fusionId: %v", f.body)
	}
	f.reply = current
	code, _, errOut = runAutomation(t, srv, "set", "a1", "--provider", "gw", "--model", "m1")
	if code != 0 {
		t.Fatalf("set provider: %d %q", code, errOut)
	}
	if f.body["fusionId"] != "" || f.body["providerId"] != "gw" || f.body["modelId"] != "m1" {
		t.Fatalf("set provider body = %v", f.body)
	}
}

func TestAutomationCheckFlags(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &fakeServer{reply: `{}`}
	srv := httptest.NewServer(f)
	defer srv.Close()

	// add --check-url sends the check; --check-when defaults to change.
	code, _, errOut := runAutomation(t, srv, "add", "--name", "n", "--prompt", "p",
		"--agent", "a", "--cron", "* * * * *", "--check-url", "https://example.com/feed")
	if code != 0 {
		t.Fatalf("add check: %d %q", code, errOut)
	}
	want := map[string]any{"kind": "url", "target": "https://example.com/feed", "when": "change"}
	if got, _ := json.Marshal(f.body["check"]); string(got) != string(must(json.Marshal(want))) {
		t.Fatalf("add check = %s body=%v", got, f.body)
	}

	// --check-tcp with match and a pattern.
	code, _, errOut = runAutomation(t, srv, "add", "--name", "n", "--prompt", "p",
		"--agent", "a", "--cron", "* * * * *", "--check-tcp", "127.0.0.1:5432",
		"--check-when", "fail")
	if code != 0 {
		t.Fatalf("add tcp: %d %q", code, errOut)
	}
	want = map[string]any{"kind": "tcp", "target": "127.0.0.1:5432", "when": "fail"}
	if got, _ := json.Marshal(f.body["check"]); string(got) != string(must(json.Marshal(want))) {
		t.Fatalf("add tcp check = %s", got)
	}

	// Both check targets at once is a usage error; so is --check-when
	// without a check on add.
	for _, args := range [][]string{
		{"add", "--name", "n", "--prompt", "p", "--agent", "a", "--cron", "x",
			"--check-url", "https://x", "--check-tcp", "h:1"},
		{"add", "--name", "n", "--prompt", "p", "--agent", "a", "--cron", "x", "--check-when", "fail"},
		{"add", "--name", "n", "--prompt", "p", "--agent", "a", "--cron", "x", "--check-pattern", "x"},
	} {
		if code, _, _ := runAutomation(t, srv, args...); code != 2 {
			t.Fatalf("%v: want exit 2, got %d", args, code)
		}
	}
}

func TestAutomationSetCheckMerge(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	current := `{"id":"a1","name":"old","prompt":"p","agentId":"bot","schedule":"cron","cron":"* * * * *",` +
		`"timezone":"UTC","thread":"new","enabled":true,"check":{"kind":"url","target":"https://example.com/feed","when":"match","pattern":"HTTP 5"},` +
		`"createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-11-01T00:00:00Z"}`
	f := &fakeServer{reply: current}
	srv := httptest.NewServer(f)
	defer srv.Close()

	// An unrelated edit carries the stored check untouched.
	code, _, errOut := runAutomation(t, srv, "set", "a1", "--name", "new")
	if code != 0 {
		t.Fatalf("set name: %d %q", code, errOut)
	}
	got, _ := json.Marshal(f.body["check"])
	want, _ := json.Marshal(map[string]any{"kind": "url", "target": "https://example.com/feed", "when": "match", "pattern": "HTTP 5"})
	if string(got) != string(want) {
		t.Fatalf("set --name check = %s", got)
	}

	// --check-when alone edits the stored check; a non-match when drops
	// the stored pattern.
	code, _, errOut = runAutomation(t, srv, "set", "a1", "--check-when", "fail")
	if code != 0 {
		t.Fatalf("set when: %d %q", code, errOut)
	}
	got, _ = json.Marshal(f.body["check"])
	want, _ = json.Marshal(map[string]any{"kind": "url", "target": "https://example.com/feed", "when": "fail"})
	if string(got) != string(want) {
		t.Fatalf("set --check-when check = %s", got)
	}

	// --check-url replaces the whole check.
	code, _, errOut = runAutomation(t, srv, "set", "a1", "--check-tcp", "db:5432")
	if code != 0 {
		t.Fatalf("set tcp: %d %q", code, errOut)
	}
	got, _ = json.Marshal(f.body["check"])
	want, _ = json.Marshal(map[string]any{"kind": "tcp", "target": "db:5432", "when": "change"})
	if string(got) != string(want) {
		t.Fatalf("set --check-tcp check = %s", got)
	}

	// --no-check removes it.
	code, _, errOut = runAutomation(t, srv, "set", "a1", "--no-check")
	if code != 0 {
		t.Fatalf("set no-check: %d %q", code, errOut)
	}
	if v, ok := f.body["check"]; !ok || v != nil {
		t.Fatalf("check = %v (want explicit null)", f.body["check"])
	}

	// --check-when on an automation without a check fails before dialing
	// the PUT — the GET still ran, the PUT must not.
	f.reply = `{"id":"a2","name":"plain","prompt":"p","agentId":"bot","schedule":"cron","cron":"* * * * *",` +
		`"timezone":"UTC","thread":"new","enabled":true,"updatedAt":"2026-11-01T00:00:00Z"}`
	code, _, errOut = runAutomation(t, srv, "set", "a2", "--check-when", "fail")
	if code != 2 || !strings.Contains(errOut, "this automation has no check") {
		t.Fatalf("set when without check: %d %q", code, errOut)
	}
	if f.method == "PUT" {
		t.Fatal("a refused check edit must not PUT")
	}
}

func TestAutomationCheckPatternNeedsMatch(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &fakeServer{reply: `{}`}
	srv := httptest.NewServer(f)
	defer srv.Close()

	// add: --check-pattern with no --check-when means change, and an
	// explicit non-match --check-when fails the same way — before any
	// request reaches the server.
	for _, args := range [][]string{
		{"add", "--name", "n", "--prompt", "p", "--agent", "a", "--cron", "x",
			"--check-url", "https://x", "--check-pattern", "ERR"},
		{"add", "--name", "n", "--prompt", "p", "--agent", "a", "--cron", "x",
			"--check-url", "https://x", "--check-when", "fail", "--check-pattern", "ERR"},
		{"add", "--name", "n", "--prompt", "p", "--agent", "a", "--cron", "x",
			"--check-tcp", "h:1", "--check-when", "change", "--check-pattern", "ERR"},
	} {
		before := f.method
		code, _, errOut := runAutomation(t, srv, args...)
		if code != 2 || !strings.Contains(errOut, "--check-pattern needs --check-when match") {
			t.Fatalf("%v: %d %q", args, code, errOut)
		}
		if f.method != before {
			t.Fatalf("%v: a refused add still dialed the server", args)
		}
	}

	// add with match and a pattern is accepted.
	code, _, errOut := runAutomation(t, srv, "add", "--name", "n", "--prompt", "p",
		"--agent", "a", "--cron", "* * * * *", "--check-url", "https://x",
		"--check-when", "match", "--check-pattern", "ERR")
	if code != 0 {
		t.Fatalf("add match: %d %q", code, errOut)
	}
	want, _ := json.Marshal(map[string]any{"kind": "url", "target": "https://x", "when": "match", "pattern": "ERR"})
	if got, _ := json.Marshal(f.body["check"]); string(got) != string(want) {
		t.Fatalf("add match check = %s", got)
	}

	// set --check-url with a pattern and no --check-when defaults to
	// change and fails before the PUT.
	f.reply = `{"id":"a1","name":"n","prompt":"p","agentId":"a","schedule":"cron","cron":"* * * * *",` +
		`"timezone":"UTC","thread":"new","enabled":true,"updatedAt":"2026-11-01T00:00:00Z"}`
	code, _, errOut = runAutomation(t, srv, "set", "a1",
		"--check-url", "https://x", "--check-pattern", "ERR")
	if code != 2 || !strings.Contains(errOut, "--check-pattern needs --check-when match") {
		t.Fatalf("set url+pattern: %d %q", code, errOut)
	}
	if f.method == "PUT" {
		t.Fatal("a refused set must not PUT")
	}

	// set --check-pattern alone on a stored change check fails after the
	// GET — the resulting condition is not match.
	f.reply = `{"id":"a1","name":"n","prompt":"p","agentId":"a","schedule":"cron","cron":"* * * * *",` +
		`"timezone":"UTC","thread":"new","enabled":true,"check":{"kind":"url","target":"https://x","when":"change"},` +
		`"updatedAt":"2026-11-01T00:00:00Z"}`
	code, _, errOut = runAutomation(t, srv, "set", "a1", "--check-pattern", "ERR")
	if code != 2 || !strings.Contains(errOut, "--check-pattern needs --check-when match") {
		t.Fatalf("set pattern on change: %d %q", code, errOut)
	}
	if f.method == "PUT" {
		t.Fatal("a refused pattern edit must not PUT")
	}

	// The same flag on a stored match check edits the pattern.
	f.reply = `{"id":"a1","name":"n","prompt":"p","agentId":"a","schedule":"cron","cron":"* * * * *",` +
		`"timezone":"UTC","thread":"new","enabled":true,"check":{"kind":"url","target":"https://x","when":"match","pattern":"OLD"},` +
		`"updatedAt":"2026-11-01T00:00:00Z"}`
	code, _, errOut = runAutomation(t, srv, "set", "a1", "--check-pattern", "NEW")
	if code != 0 {
		t.Fatalf("set pattern on match: %d %q", code, errOut)
	}
	want, _ = json.Marshal(map[string]any{"kind": "url", "target": "https://x", "when": "match", "pattern": "NEW"})
	if got, _ := json.Marshal(f.body["check"]); string(got) != string(want) {
		t.Fatalf("set pattern check = %s", got)
	}

	// set --check-when change on that stored match check still drops the
	// pattern — no pattern flag was given, so no refusal.
	code, _, errOut = runAutomation(t, srv, "set", "a1", "--check-when", "change")
	if code != 0 {
		t.Fatalf("set when change: %d %q", code, errOut)
	}
	want, _ = json.Marshal(map[string]any{"kind": "url", "target": "https://x", "when": "change"})
	if got, _ := json.Marshal(f.body["check"]); string(got) != string(want) {
		t.Fatalf("set when change check = %s", got)
	}
}
