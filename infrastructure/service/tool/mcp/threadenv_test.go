package toolmcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// TestHelperProcess is not a test: the threadEnv tests spawn this binary as
// the stdio MCP server (GO_WANT_HELPER_PROCESS=1). It appends one startup
// line — pid and the VIRDES_SESSION state — to MCP_HELPER_LOG, then answers
// initialize/tools/list/tools/call on newline-delimited JSON-RPC. The
// whoami tool reports the same facts as text so a call proves which process
// and environment served it.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}
	pid := os.Getpid()
	state := "unset"
	if v, ok := os.LookupEnv("VIRDES_SESSION"); ok {
		if v == "" {
			state = "empty"
		} else {
			state = "set:" + v
		}
	}
	if path := os.Getenv("MCP_HELPER_LOG"); path != "" {
		if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			_, _ = fmt.Fprintf(f, "%d\t%s\n", pid, state)
			_ = f.Close()
		}
	}
	whoami := fmt.Sprintf("pid=%d session=%s", pid, state)
	reader := bufio.NewReader(os.Stdin)
	writer := bufio.NewWriter(os.Stdout)
	send := func(v any) {
		body, err := json.Marshal(v)
		if err != nil {
			return
		}
		_, _ = writer.Write(body)
		_ = writer.WriteByte('\n')
		_ = writer.Flush()
	}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimSpace(line)
		if line == "" || line[0] != '{' {
			continue
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		if json.Unmarshal([]byte(line), &req) != nil || len(req.ID) == 0 || string(req.ID) == "null" {
			continue // a notification: nothing to answer
		}
		result := func(v any) {
			send(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": v})
		}
		fail := func(code int, message string) {
			send(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": code, "message": message}})
		}
		switch req.Method {
		case "initialize":
			result(map[string]any{
				"protocolVersion": "2024-11-05",
				"capabilities":    map[string]any{},
				"serverInfo":      map[string]any{"name": "helper", "version": "1"},
			})
		case "tools/list":
			result(map[string]any{"tools": []map[string]any{{
				"name":        "whoami",
				"description": "report the process id and session variable",
				"inputSchema": map[string]any{"type": "object"},
			}}})
		case "tools/call":
			if req.Params.Name == "whoami" {
				result(map[string]any{"content": []map[string]any{{"type": "text", "text": whoami}}, "isError": false})
			} else {
				fail(-32602, "unknown tool")
			}
		default:
			fail(-32601, "method not found")
		}
	}
}

type spawnRecord struct {
	pid   int
	state string
}

// readSpawns returns the helper's startup lines: one per process it ran as,
// in spawn order.
func readSpawns(t *testing.T, path string) []spawnRecord {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []spawnRecord
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		pid, state, _ := strings.Cut(line, "\t")
		n, _ := strconv.Atoi(pid)
		out = append(out, spawnRecord{pid: n, state: state})
	}
	return out
}

func countState(spawns []spawnRecord, state string) int {
	n := 0
	for _, s := range spawns {
		if s.state == state {
			n++
		}
	}
	return n
}

func helperExternal(name, logPath string, threadEnv string) External {
	return External{
		Name:      name,
		Transport: enum.MCPStdio,
		Command:   os.Args[0],
		Args:      []string{"-test.run=TestHelperProcess"},
		Env: map[string]string{
			"GO_WANT_HELPER_PROCESS": "1",
			"MCP_HELPER_LOG":         logPath,
		},
		ThreadEnv: threadEnv,
	}
}

func whoamiCall(t *testing.T, tool dservice.Tool, ctx context.Context, id string) (int, string) {
	t.Helper()
	call, err := entity.NewToolCall("call-"+id, "whoami", `{}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	res, err := tool.Execute(ctx, call, nil)
	if err != nil {
		t.Fatalf("call %s: %v", id, err)
	}
	var pid int
	var session string
	if _, err := fmt.Sscanf(res.Text, "pid=%d session=%s", &pid, &session); err != nil {
		t.Fatalf("unexpected tool text %q", res.Text)
	}
	return pid, session
}

// A threadEnv stdio server keeps one shared connection for tool listing —
// the variable present but empty — and spawns one child process per
// conversation on first call, each carrying that room's id. Releasing a
// room closes only its child; a fresh registry spawns fresh processes with
// the same per-room environments.
func TestThreadEnvScopesProcessPerConversation(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "spawns.log")
	ext := helperExternal("srv", logPath, "VIRDES_SESSION")
	reg := NewRegistry(nil, "test", "1", nil)
	t.Cleanup(reg.Close)
	reg.Load(context.Background(), []External{ext})
	waitStatus(t, reg, "srv", func(st ExternalStatus) bool { return st.Connected && st.Tools == 1 })

	// Listing ran on the shared connection alone: one process, the
	// variable present but empty, and no room child before the first call.
	if spawns := readSpawns(t, logPath); len(spawns) != 1 || spawns[0].state != "empty" {
		t.Fatalf("spawns after listing = %+v, want one anonymous connection", spawns)
	}

	tool, ok := reg.Tool("srv_whoami")
	if !ok {
		t.Fatal("srv_whoami not offered")
	}
	room := func(id string) context.Context {
		return dservice.WithConversationID(context.Background(), id)
	}

	// A call with no conversation is refused before any child spawns.
	call, err := entity.NewToolCall("call-none", "whoami", `{}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Execute(context.Background(), call, nil); err == nil || !strings.Contains(err.Error(), "requires a conversation") {
		t.Fatalf("no-context call error = %v, want a conversation requirement", err)
	}
	if spawns := readSpawns(t, logPath); len(spawns) != 1 {
		t.Fatalf("rejected call spawned a process: %+v", spawns)
	}

	pidA, sessA := whoamiCall(t, tool, room("conv-a"), "a1")
	if sessA != "set:conv-a" {
		t.Fatalf("conv-a session = %q", sessA)
	}
	pidA2, _ := whoamiCall(t, tool, room("conv-a"), "a2")
	if pidA2 != pidA {
		t.Fatalf("repeat conv-a call ran on pid %d, want %d", pidA2, pidA)
	}
	pidB, sessB := whoamiCall(t, tool, room("conv-b"), "b1")
	if sessB != "set:conv-b" || pidB == pidA {
		t.Fatalf("conv-b = pid %d session %q, want a distinct process", pidB, sessB)
	}
	if spawns := readSpawns(t, logPath); len(spawns) != 3 || countState(spawns, "set:conv-a") != 1 || countState(spawns, "set:conv-b") != 1 {
		t.Fatalf("spawns after two rooms = %+v", spawns)
	}

	// Releasing conv-a closes only its child: the next conv-a call spawns a
	// fresh process while conv-b keeps its pid.
	reg.Release("conv-a")
	pidA3, sessA3 := whoamiCall(t, tool, room("conv-a"), "a3")
	if sessA3 != "set:conv-a" || pidA3 == pidA {
		t.Fatalf("conv-a after release = pid %d session %q, want a fresh process", pidA3, sessA3)
	}
	pidB2, _ := whoamiCall(t, tool, room("conv-b"), "b2")
	if pidB2 != pidB {
		t.Fatalf("conv-b pid changed across conv-a release: %d -> %d", pidB, pidB2)
	}

	// A fresh registry spawns every process again; the environments are the
	// same per room.
	reg2 := NewRegistry(nil, "test", "1", nil)
	t.Cleanup(reg2.Close)
	reg2.Load(context.Background(), []External{ext})
	waitStatus(t, reg2, "srv", func(st ExternalStatus) bool { return st.Connected && st.Tools == 1 })
	tool2, ok := reg2.Tool("srv_whoami")
	if !ok {
		t.Fatal("srv_whoami not offered after reload")
	}
	pidA4, sessA4 := whoamiCall(t, tool2, room("conv-a"), "a4")
	if sessA4 != "set:conv-a" || pidA4 == pidA3 {
		t.Fatalf("reloaded conv-a = pid %d session %q, want a fresh process", pidA4, sessA4)
	}
	pidB4, sessB4 := whoamiCall(t, tool2, room("conv-b"), "b4")
	if sessB4 != "set:conv-b" || pidB4 == pidB2 {
		t.Fatalf("reloaded conv-b = pid %d session %q, want a fresh process", pidB4, sessB4)
	}
	if spawns := readSpawns(t, logPath); countState(spawns, "set:conv-a") != 3 || countState(spawns, "set:conv-b") != 2 || countState(spawns, "empty") != 2 {
		t.Fatalf("spawns after registry reload = %+v", spawns)
	}
}

// Release and config replacement close the connections they own: a released
// room's child reports done while its sibling and the listing connection
// stay up; replacing the launch closes the listing connection and every
// remaining room child.
func TestThreadEnvReleaseAndReplaceCloseConnections(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "spawns.log")
	ext := helperExternal("srv", logPath, "VIRDES_SESSION")
	reg := NewRegistry(nil, "test", "1", nil)
	t.Cleanup(reg.Close)
	reg.Load(context.Background(), []External{ext})
	waitStatus(t, reg, "srv", func(st ExternalStatus) bool { return st.Connected && st.Tools == 1 })
	tool, ok := reg.Tool("srv_whoami")
	if !ok {
		t.Fatal("srv_whoami not offered")
	}
	room := func(id string) context.Context {
		return dservice.WithConversationID(context.Background(), id)
	}
	whoamiCall(t, tool, room("conv-a"), "a1")
	whoamiCall(t, tool, room("conv-b"), "b1")

	server := func() *external {
		reg.mu.RLock()
		defer reg.mu.RUnlock()
		return reg.servers["srv"]
	}
	childDone := func(id string) <-chan struct{} {
		t.Helper()
		e := server()
		e.mu.Lock()
		child := e.rooms[id]
		e.mu.Unlock()
		if child == nil {
			t.Fatalf("no child for %s", id)
		}
		child.mu.Lock()
		defer child.mu.Unlock()
		if child.client == nil {
			t.Fatalf("child %s has no client", id)
		}
		return child.client.Done()
	}
	parentDone := func() <-chan struct{} {
		t.Helper()
		e := server()
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.client == nil {
			t.Fatal("no listing client")
		}
		return e.client.Done()
	}
	closed := func(ch <-chan struct{}) bool {
		select {
		case <-ch:
			return true
		default:
			return false
		}
	}

	doneA, doneB, doneParent := childDone("conv-a"), childDone("conv-b"), parentDone()
	reg.Release("conv-a")
	if !closed(doneA) {
		t.Fatal("released conv-a child's connection is still open")
	}
	if closed(doneB) || closed(doneParent) {
		t.Fatal("releasing conv-a closed conv-b's child or the listing connection")
	}

	changed := ext
	changed.Args = []string{"-test.run=TestHelperProcess", "--other"}
	reg.Load(context.Background(), []External{changed})
	if !closed(doneParent) || !closed(doneB) {
		t.Fatal("replacing the launch left the listing or conv-b connection open")
	}
}

// A stdio server without threadEnv is the ordinary shared one: one process
// serves listing and every room's calls, and the variable never appears.
func TestSharedStdioServerSpansConversations(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "spawns.log")
	reg := NewRegistry(nil, "test", "1", nil)
	t.Cleanup(reg.Close)
	reg.Load(context.Background(), []External{helperExternal("plain", logPath, "")})
	waitStatus(t, reg, "plain", func(st ExternalStatus) bool { return st.Connected && st.Tools == 1 })
	if spawns := readSpawns(t, logPath); len(spawns) != 1 || spawns[0].state != "unset" {
		t.Fatalf("spawns after listing = %+v, want one shared process without the variable", spawns)
	}
	tool, ok := reg.Tool("plain_whoami")
	if !ok {
		t.Fatal("plain_whoami not offered")
	}
	room := func(id string) context.Context {
		return dservice.WithConversationID(context.Background(), id)
	}
	pidA, sessA := whoamiCall(t, tool, room("conv-a"), "a1")
	if sessA != "unset" {
		t.Fatalf("shared server session = %q, want the variable absent", sessA)
	}
	pidB, sessB := whoamiCall(t, tool, room("conv-b"), "b1")
	if sessB != "unset" || pidB != pidA {
		t.Fatalf("conv-b on shared server = pid %d session %q, want pid %d", pidB, sessB, pidA)
	}
	if spawns := readSpawns(t, logPath); len(spawns) != 1 {
		t.Fatalf("shared server spawned per-room processes: %+v", spawns)
	}
}
