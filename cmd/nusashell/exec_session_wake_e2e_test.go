package main

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// sessionIDPattern finds the id an exec_session result announced.
var sessionIDPattern = regexp.MustCompile(`session ID (\d+)`)

// wakeRecord is the line a wake turn writes into history: a system-typed
// message that carries the room's unread completions. A harness reminder of the
// same records is a different line (user(harness)) and does not wake anything.
const wakeRecord = "user(system): Background completions"

// TestExecSessionExitReadEndToEnd runs the shipped binary against the scripted
// provider. An exit an exec_session call returns is read there: it must leave
// no completion record for the room at all, and a later write_stdin poll of a
// parked exit must not wake the room. A session still running when its turn
// ends must wake the room exactly once.
func TestExecSessionExitReadEndToEnd(t *testing.T) {
	var f *workerServerFixture
	script := func(marker, userText string, stage int, tools []string) scriptAnswer {
		// A wake turn carries the record as its own message, with no scenario marker.
		if marker == "__other__" && strings.Contains(userText, "Background completions") {
			return scriptAnswer{content: "wake read: the background session finished."}
		}
		switch marker {
		case "E2E-EXIT-QUICK":
			if stage == 1 {
				return scriptAnswer{toolCalls: []e2eCall{{name: "exec_session", args: `{"command":"echo quick-check","wake":true}`}}}
			}
			return scriptAnswer{content: "quick check passed."}
		case "E2E-EXIT-POLL":
			switch stage {
			case 1:
				return scriptAnswer{toolCalls: []e2eCall{{name: "exec_session", args: `{"command":"sleep 1; echo late-line; exit 0","wake":true,"yield_time_ms":250}`}}}
			case 2:
				// A slow blocking command keeps the turn busy while the session exits.
				return scriptAnswer{toolCalls: []e2eCall{{name: "exec", args: `{"command":"sleep 2"}`}}}
			case 3:
				bodies, _, _ := f.rec.snapshot()
				m := sessionIDPattern.FindSubmatch(bodies[len(bodies)-1])
				if m == nil {
					return scriptAnswer{content: "no session id in the request."}
				}
				return scriptAnswer{toolCalls: []e2eCall{{name: "write_stdin", args: fmt.Sprintf(`{"session_id":%s,"chars":""}`, m[1])}}}
			}
			return scriptAnswer{content: "poll read the late line."}
		case "E2E-EXIT-SLOW":
			if stage == 1 {
				return scriptAnswer{toolCalls: []e2eCall{{name: "exec_session", args: `{"command":"sleep 1; echo late-line","wake":true,"yield_time_ms":250}`}}}
			}
			return scriptAnswer{content: "started the slow check."}
		}
		return scriptAnswer{content: "unhandled e2e request."}
	}

	f = newWorkerServerFixture(t, 4, 3, script)
	workspace := filepath.Join(f.base, "ws")

	// The exit came back inside the call that started it: no record, no reminder, no wake.
	f.seedRoom("c_exit_quick", workspace)
	f.send("c_exit_quick", "in-exit-quick-1", "E2E-EXIT-QUICK: run the quick check")
	waitFor(t, "the quick check's answer", func() bool {
		tr, _ := f.transcript("c_exit_quick")
		return strings.Contains(tr, "quick check passed.")
	})
	time.Sleep(2 * time.Second)
	if tr, _ := f.transcript("c_exit_quick"); strings.Contains(tr, "Background completions") {
		t.Fatalf("an exit the call returned left a completion record:\n%s", tr)
	}

	// The poll reads an exit that parked while the turn was busy; the room is not woken for it.
	f.seedRoom("c_exit_poll", workspace)
	f.send("c_exit_poll", "in-exit-poll-1", "E2E-EXIT-POLL: start, wait, then poll the session")
	waitFor(t, "the polled exit's answer", func() bool {
		tr, _ := f.transcript("c_exit_poll")
		return strings.Contains(tr, "poll read the late line.")
	})
	time.Sleep(2 * time.Second)
	if tr, _ := f.transcript("c_exit_poll"); strings.Contains(tr, wakeRecord) {
		t.Fatalf("a poll that read the exit woke its room:\n%s", tr)
	}

	// Control: a session that outlives its turn still wakes the room, exactly once.
	f.seedRoom("c_exit_slow", workspace)
	f.send("c_exit_slow", "in-exit-slow-1", "E2E-EXIT-SLOW: start the slow check and end")
	waitFor(t, "the slow check's wake read", func() bool {
		tr, _ := f.transcript("c_exit_slow")
		return strings.Contains(tr, "wake read: the background session finished.")
	})
	tr, _ := f.transcript("c_exit_slow")
	if n := strings.Count(tr, wakeRecord); n != 1 {
		t.Fatalf("wake records for the slow check = %d, want exactly 1:\n%s", n, tr)
	}
}
