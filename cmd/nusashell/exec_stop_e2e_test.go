//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestStopAndRestartOfAgentCommandsEndToEnd runs the shipped binary. The owner
// stops one command and the turn goes on; the agent stops its own session; and
// sessions that outlive a killed server are ended by the next one, which tells
// the agent, waking the room only for the session that asked for it.
func TestStopAndRestartOfAgentCommandsEndToEnd(t *testing.T) {
	var f *serverFixture
	pids := t.TempDir()
	// A child outside the command's process group: only a stop of the whole
	// tree reaches it.
	background := func(name string) string {
		return fmt.Sprintf(`setsid sh -c 'echo $$ > %s; exec sleep 300' & echo started; wait`, filepath.Join(pids, name))
	}
	call := func(name string, args map[string]any) scriptAnswer {
		raw, _ := json.Marshal(args)
		return scriptAnswer{toolCalls: []e2eCall{{name: name, args: string(raw)}}}
	}
	lastSession := func() int {
		bodies, _, _ := f.rec.snapshot()
		if m := sessionIDPattern.FindAllSubmatch(bodies[len(bodies)-1], -1); m != nil {
			id, _ := strconv.Atoi(string(m[len(m)-1][1]))
			return id
		}
		return 0
	}
	script := func(marker, userText string, stage int, _ []string) scriptAnswer {
		if marker == "__other__" && strings.Contains(userText, "Background completions") {
			return scriptAnswer{content: "wake read: the restart ended it."}
		}
		switch marker {
		case "E2E-STOP-EXEC":
			if stage == 1 {
				return call("exec", map[string]any{"command": background("exec")})
			}
			return scriptAnswer{content: "went on without the command."}
		case "E2E-STOP-SESSION":
			switch stage {
			case 1:
				return call("exec_session", map[string]any{"command": "trap '' INT; " + background("session"), "yield_time_ms": 1000})
			case 2:
				return call("stop_session", map[string]any{"session_id": lastSession()})
			}
			return scriptAnswer{content: "stopped my session."}
		case "E2E-CRASH":
			if stage <= 2 {
				name := []string{"quiet", "waking"}[stage-1]
				return call("exec_session", map[string]any{"command": background(name), "description": "Keep " + name, "wake": stage == 2, "yield_time_ms": 1000})
			}
			return scriptAnswer{content: "both sessions run."}
		}
		return scriptAnswer{content: "unhandled e2e request."}
	}
	f = newServerFixture(t, script)
	workspace := filepath.Join(f.base, "ws")
	transcript := func(room string) string {
		tr, _ := f.transcript(room)
		return tr
	}
	// What the model was told: a tool's result travels in the next request.
	told := func(text string) bool {
		bodies, _, _ := f.rec.snapshot()
		return strings.Contains(string(bodies[len(bodies)-1]), text)
	}
	pid := func(name string) int {
		n := 0
		waitFor(t, "the background process "+name, func() bool {
			b, _ := os.ReadFile(filepath.Join(pids, name))
			n, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			return n > 0
		})
		t.Cleanup(func() { _ = syscall.Kill(n, syscall.SIGKILL) })
		return n
	}
	alive := func(pid int) bool {
		stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		return err == nil && !strings.Contains(string(stat), ") Z ")
	}

	// The owner stops one command.
	f.seedRoom("c_stop_exec", workspace)
	ws := dialStreamCrashSocket(t, f)
	defer ws.Close()
	sendStreamCrashTurn(t, ws, "c_stop_exec", "req-stop", "E2E-STOP-EXEC: run it")
	var started struct {
		CallID string `json:"callId"`
	}
	_ = ws.SetReadDeadline(time.Now().Add(30 * time.Second))
	for started.CallID == "" {
		var fr streamCrashFrame
		if err := ws.ReadJSON(&fr); err != nil {
			t.Fatalf("waiting for turn.tool_started: %v", err)
		}
		if fr.Type == "turn.tool_started" {
			if err := json.Unmarshal(fr.Payload, &started); err != nil {
				t.Fatal(err)
			}
		}
	}
	execChild := pid("exec")
	body, _ := json.Marshal(started)
	if code, resp := f.apiPost("/api/conversations/c_stop_exec/commands/stop", string(body)); code != http.StatusNoContent {
		t.Fatalf("stop = %d %s", code, resp)
	}
	waitFor(t, "the turn to go on", func() bool { return strings.Contains(transcript("c_stop_exec"), "went on without the command.") })
	if !told("started") || !told("(interrupted by user after ") || !told("The owner stopped this command, not your turn.") {
		t.Fatal("the model was not told that the owner stopped its command")
	}
	waitFor(t, "the stopped command's child to end", func() bool { return !alive(execChild) })
	if code, _ := f.apiPost("/api/conversations/c_stop_exec/commands/stop", string(body)); code != http.StatusNotFound {
		t.Fatalf("stopping a finished command = %d", code)
	}

	// The agent stops its own session, one that ignores Ctrl-C.
	f.seedRoom("c_stop_session", workspace)
	f.send("c_stop_session", "in-stop-session", "E2E-STOP-SESSION: start and stop")
	waitFor(t, "the agent's stop", func() bool { return strings.Contains(transcript("c_stop_session"), "stopped my session.") })
	if !told("Process exited (stopped by agent)") {
		t.Fatal("stop_session did not answer with the session's end")
	}
	sessionChild := pid("session")
	waitFor(t, "the stopped session's child to end", func() bool { return !alive(sessionChild) })

	// The server dies under two running sessions.
	f.seedRoom("c_crash", workspace)
	f.send("c_crash", "in-crash", "E2E-CRASH: start two sessions")
	waitFor(t, "both sessions", func() bool { return strings.Contains(transcript("c_crash"), "both sessions run.") })
	quiet, waking := pid("quiet"), pid("waking")
	f.kill()
	if !alive(quiet) || !alive(waking) {
		t.Fatal("the sessions died with the server: this case no longer proves the cleanup")
	}
	f.start()
	if alive(quiet) || alive(waking) {
		t.Fatal("a session of the killed server still runs under the next one")
	}
	waitFor(t, "the room to hear of the restart", func() bool { return strings.Contains(transcript("c_crash"), "wake read: the restart ended it.") })
	tr := transcript("c_crash")
	if strings.Count(tr, wakeRecord) != 1 || strings.Count(tr, "ended by a nusashell restart") != 2 ||
		!strings.Contains(tr, "It ran: Keep quiet") || !strings.Contains(tr, "It ran: Keep waking") {
		t.Fatalf("the restart's record:\n%s", tr)
	}
}
