// Command fake-acp-agent is a deterministic ACP agent used by tests and for
// exercising the NusaShell web UI without a network-backed agent. It streams a
// thought, a plan, a tool call and a permission request before answering.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/service/mcp"
)

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   any             `json:"error,omitempty"`
}

// availableCommands is the session's advertised slash-command surface. Tests
// override it through the agent launch environment; "none" means the agent
// truly reports no commands, while comma-separated names report exactly those.
func availableCommands() []any {
	raw := strings.TrimSpace(os.Getenv("FAKE_ACP_COMMANDS"))
	if raw == "none" {
		return nil
	}
	if raw == "empty" {
		return []any{}
	}
	names := []string{"compact"}
	if raw != "" {
		names = strings.Split(raw, ",")
	}
	out := make([]any, 0, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		out = append(out, map[string]any{"name": name, "description": "Fake command " + name})
	}
	return out
}

// keptSession is one session of FAKE_ACP_HISTORY, a JSON file with the
// sessions this agent kept from before: what session/list answers, and the
// updates session/load and _session/read replay.
type keptSession struct {
	SessionID string           `json:"sessionId"`
	Cwd       string           `json:"cwd"`
	Title     string           `json:"title,omitempty"`
	UpdatedAt string           `json:"updatedAt,omitempty"`
	Replay    []map[string]any `json:"replay,omitempty"`
}

func keptSessions() []keptSession {
	raw, err := os.ReadFile(os.Getenv("FAKE_ACP_HISTORY"))
	if err != nil {
		return nil
	}
	var kept []keptSession
	_ = json.Unmarshal(raw, &kept)
	return kept
}

func keptReplay(params json.RawMessage) (id string, updates []map[string]any) {
	var req struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(params, &req)
	for _, k := range keptSessions() {
		if k.SessionID == req.SessionID {
			return k.SessionID, k.Replay
		}
	}
	return req.SessionID, nil
}

type server struct {
	mu      sync.Mutex
	out     *bufio.Writer
	nextID  int
	pending map[string]chan json.RawMessage
	cancel  chan struct{}
	values  map[string]any
	legacy  bool
	// modelSet records whether a set_config_option picked the model, as
	// opposed to the value the process was seeded with — the gate behind
	// which EFFORT_AFTER_MODEL's dependent option hides.
	modelSet bool
	busy     bool
	// sessionCounter mints a unique id per session/new like a real agent.
	// current is the id the latest session call addressed; updates carry it.
	sessionCounter int
	current        string
	// mcp are the MCP servers the latest session call handed over, by name.
	mcp map[string]mcpServer
	// cwd is the working directory of the latest session call.
	cwd string
	// sessionDirs are the additional directories each session call carried,
	// used only by deterministic filesystem fixtures.
	sessionDirs map[string][]string
	// authed reports a sign-in; with FAKE_ACP_AUTH=1 sessions need one.
	authed bool
	// openSessions are the session ids a session call opened and no
	// session/close or session/delete ended — like the real Claude, which
	// refreshes its usage only through a live session.
	openSessions map[string]bool
	// lastQuota is the quota/status answer the last live session read;
	// with no open session quota/status repeats it, like the real agent's
	// stale snapshot.
	lastQuota json.RawMessage
	// clientCaps is the clientCapabilities object of the latest initialize —
	// agents gate offered options on what the client says it understands.
	clientCaps map[string]any
	// authCancels are the done channels of in-flight authenticate calls,
	// keyed by the request's raw JSON id — $/cancel_request closes them.
	authCancels map[string]chan struct{}
	// spamOnce starts the FAKE_ACP_UPDATE_SPAM reporter once per process.
	spamOnce sync.Once
}

type mcpServer struct {
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
	Env     []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"env"`
}

func main() {
	// terminalDemo re-executes this binary as a plain process: print two
	// chunks with a pause between them and exit 3. Deterministic output and a
	// nonzero exit code without depending on a system shell, which is not
	// guaranteed to exist on Windows.
	if len(os.Args) > 1 && os.Args[1] == "--emit-terminal-hang" {
		// A child that never exits — the wait_for_exit cap test's subject.
		select {}
	}
	if len(os.Args) > 1 && os.Args[1] == "--emit-terminal-demo" {
		fmt.Print("first")
		time.Sleep(500 * time.Millisecond)
		fmt.Print("second")
		os.Exit(3)
	}
	if len(os.Args) > 1 && os.Args[1] == "--emit-terminal-env" {
		count := 0
		for _, entry := range os.Environ() {
			name, value, _ := strings.Cut(entry, "=")
			if strings.EqualFold(name, "PATH") {
				count++
				fmt.Printf("PATH=%s\n", value)
			}
		}
		fmt.Printf("PATH_KEYS=%d\n", count)
		return
	}
	// --login is the "Terminal login" method's command: an interactive
	// sign-in that asks for a name on the terminal and exits.
	if len(os.Args) > 1 && os.Args[len(os.Args)-1] == "--login" {
		fmt.Print("Fake ACP sign-in\r\nName: ")
		name, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		fmt.Printf("Signed in as %s.\r\n", strings.TrimSpace(name))
		return
	}
	s := &server{
		out:          bufio.NewWriter(os.Stdout),
		pending:      map[string]chan json.RawMessage{},
		cancel:       make(chan struct{}),
		values:       map[string]any{"mode": "ask", "model": "fake-fast"},
		legacy:       os.Getenv("FAKE_ACP_MODES") == "legacy",
		openSessions: map[string]bool{},
		sessionDirs:  map[string][]string{},
		authCancels:  map[string]chan struct{}{},
	}
	if os.Getenv("FAKE_ACP_GROUP_MODELS") == "1" {
		// The #285 design-B surface: bracketed model ids whose keys the
		// session options do not declare — the catalog groups them by base
		// and the member id is the sendable value.
		current := os.Getenv("FAKE_ACP_GROUP_CURRENT")
		if current == "" {
			current = "default[]"
		}
		s.values["model"] = current
		s.values["reasoning_effort"] = "low"
	}
	if os.Getenv("FAKE_ACP_BOOL_WHEN_CAP") == "1" {
		s.values["cap_bool"] = false
	}
	fmt.Fprintln(os.Stderr, "fake-acp: started, pid", os.Getpid())
	if os.Getenv("FAKE_ACP_REPORT_PATH") == "1" {
		for _, entry := range os.Environ() {
			name, value, _ := strings.Cut(entry, "=")
			if strings.EqualFold(name, "PATH") {
				trace("path " + value)
			}
		}
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 32*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var msg message
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			continue
		}
		if msg.Method == "" && len(msg.ID) > 0 {
			key := string(msg.ID)
			s.mu.Lock()
			ch := s.pending[key]
			delete(s.pending, key)
			s.mu.Unlock()
			if ch != nil {
				select {
				case ch <- msg.Result:
				default:
				}
			}
			continue
		}
		// Prompt and cancel state changes happen here, in stdin order, so a
		// cancel always targets the prompt written before it.
		switch msg.Method {
		case "session/prompt":
			if os.Getenv("FAKE_ACP_AUTH") == "1" && os.Getenv("FAKE_ACP_AUTH_OPEN") == "1" {
				s.mu.Lock()
				authed := s.authed
				s.mu.Unlock()
				if !authed {
					s.write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32000, "message": "Authentication required"}})
					break
				}
			}
			if os.Getenv("FAKE_ACP_MIDTURN") == "1" && s.isBusy() {
				go s.steerPrompt(msg)
				break
			}
			s.setBusy(true)
			cancel := s.newPromptCancel()
			s.startPrompt(msg, cancel)
		case "session/cancel":
			s.closeCancel()
		case "$/cancel_request":
			s.cancelRequest(msg)
		default:
			go s.handle(msg)
		}
	}
}

func (s *server) newPromptCancel() chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancel = make(chan struct{})
	return s.cancel
}

func (s *server) isBusy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.busy
}

func (s *server) setBusy(v bool) {
	s.mu.Lock()
	s.busy = v
	s.mu.Unlock()
}

func (s *server) steerPrompt(msg message) {
	var p struct {
		Prompt []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"prompt"`
	}
	_ = json.Unmarshal(msg.Params, &p)
	text := strings.TrimSpace(promptText(p.Prompt))
	trace("steer " + text)
	s.update(map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"messageId":     "steer",
		"content":       map[string]any{"type": "text", "text": "saw-steer: " + text},
	})
	s.respond(msg.ID, map[string]any{"stopReason": "end_turn"})
}

func (s *server) closeCancel() {
	trace("cancel")
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.cancel:
	default:
		close(s.cancel)
	}
}

func (s *server) handle(msg message) {
	switch msg.Method {
	case "initialize":
		var init struct {
			ClientCapabilities map[string]any `json:"clientCapabilities"`
		}
		_ = json.Unmarshal(msg.Params, &init)
		s.mu.Lock()
		s.clientCaps = init.ClientCapabilities
		s.mu.Unlock()
		if dump := os.Getenv("FAKE_ACP_CAPS_DUMP"); dump != "" {
			raw, _ := json.Marshal(init.ClientCapabilities)
			_ = os.WriteFile(dump, raw, 0o600)
		}
		compaction := false
		if sess, ok := init.ClientCapabilities["session"].(map[string]any); ok {
			_, compaction = sess["compaction"]
		}
		promptLog(map[string]any{"event": "initialize", "compaction": compaction})
		caps := map[string]any{
			"loadSession": os.Getenv("FAKE_ACP_NO_RESTORE") != "1",
			"promptCapabilities": map[string]any{
				"image": true, "audio": false, "embeddedContext": true,
			},
			"mcpCapabilities": map[string]any{"http": true, "sse": true},
			"sessionCapabilities": map[string]any{
				"list":   map[string]any{},
				"delete": map[string]any{},
				"close":  map[string]any{},
			},
			"auth": map[string]any{},
		}
		if os.Getenv("FAKE_ACP_SYSTEM_PROMPT") == "1" && os.Getenv("FAKE_ACP_NO_SYSTEM_PROMPT") != "1" {
			caps["sessionCapabilities"].(map[string]any)["systemPrompt"] = map[string]any{}
		}
		if os.Getenv("FAKE_ACP_RESUME") == "1" {
			caps["sessionCapabilities"].(map[string]any)["resume"] = map[string]any{}
		}
		// An empty object is how an agent says yes to a capability that has no
		// options; Devin advertises additionalDirectories this way.
		if os.Getenv("FAKE_ACP_ADDITIONAL_DIRS") == "1" {
			caps["sessionCapabilities"].(map[string]any)["additionalDirectories"] = map[string]any{}
		}
		if os.Getenv("FAKE_ACP_AUDIO") == "1" {
			caps["promptCapabilities"].(map[string]any)["audio"] = true
		}
		meta := map[string]any{}
		if os.Getenv("FAKE_ACP_MIDTURN") == "1" {
			meta["cognition.ai/midTurnPrompts"] = true
		}
		if os.Getenv("FAKE_ACP_STEERING") == "1" {
			meta["steering"] = true
		}
		if os.Getenv("FAKE_ACP_SESSION_READ") == "1" {
			meta["sessionRead"] = map[string]any{"supported": true}
		}
		if len(meta) > 0 {
			caps["_meta"] = meta
		}
		auths := []any{}
		authCaps := caps["auth"].(map[string]any)
		if os.Getenv("FAKE_ACP_AUTH") == "1" {
			auths = []any{
				map[string]any{"id": "fake-login", "name": "Fake account", "description": "Signs in instantly"},
				map[string]any{"id": "fake-terminal", "name": "Terminal login", "type": "terminal", "args": []string{"--login"}},
			}
			authCaps["logout"] = map[string]any{}
			if os.Getenv("FAKE_ACP_AUTH_DEVICE") == "1" && elicitationURL(s.clientCaps) {
				auths = append(auths, map[string]any{"id": "chat-gpt-device-code", "name": "Fake device code"})
			}
			if os.Getenv("FAKE_ACP_AUTH_APIKEY") == "1" {
				auths = append(auths,
					map[string]any{"id": "api-key-openai", "name": "OpenAI API key",
						"_meta": map[string]any{"api-key": map[string]any{"provider": "openai"}}},
					map[string]any{"id": "api-key-google", "name": "Google API key",
						"_meta": map[string]any{"api-key": map[string]any{"provider": "google"}}},
				)
			}
		}
		if os.Getenv("FAKE_ACP_AUTH_STATUS") == "1" {
			authCaps["status"] = map[string]any{}
		}
		if quotaEnabled() {
			caps["quota"] = map[string]any{}
			authCaps["status"] = map[string]any{}
		}
		s.respond(msg.ID, map[string]any{
			"protocolVersion":   1,
			"agentCapabilities": caps,
			"authMethods":       auths,
			"agentInfo":         map[string]any{"name": "fake-acp", "title": "Fake ACP Agent", "version": "0.1.0"},
		})
	case "authenticate":
		var authReq struct {
			MethodID string `json:"methodId"`
		}
		_ = json.Unmarshal(msg.Params, &authReq)
		if authReq.MethodID == "chat-gpt-device-code" && os.Getenv("FAKE_ACP_AUTH_DEVICE") == "1" {
			s.deviceSignIn(msg)
			return
		}
		s.mu.Lock()
		s.authed = true
		s.mu.Unlock()
		fmt.Fprintln(os.Stderr, "fake-acp: signed in")
		s.respond(msg.ID, map[string]any{})
	case "logout":
		s.mu.Lock()
		s.authed = false
		s.mu.Unlock()
		fmt.Fprintln(os.Stderr, "fake-acp: signed out")
		s.respond(msg.ID, map[string]any{})
	case "session/new":
		s.mu.Lock()
		authed := s.authed
		s.mu.Unlock()
		if os.Getenv("FAKE_ACP_AUTH") == "1" && !authed && os.Getenv("FAKE_ACP_AUTH_OPEN") != "1" {
			fmt.Fprintln(os.Stderr, "fake-acp: refusing session/new, not signed in")
			s.write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32000, "message": "Authentication required"}})
			return
		}
		traceSessionPrompt(msg.Method, msg.Params)
		trace("session_new")
		var request struct {
			Cwd                   string      `json:"cwd"`
			MCPServers            []mcpServer `json:"mcpServers"`
			AdditionalDirectories []string    `json:"additionalDirectories"`
		}
		if json.Unmarshal(msg.Params, &request) == nil {
			s.mu.Lock()
			s.cwd = request.Cwd
			s.mcp = map[string]mcpServer{}
			for _, server := range request.MCPServers {
				trace("session_mcp " + server.Name)
				s.mcp[server.Name] = server
			}
			s.mu.Unlock()
		}
		id := s.newSessionID()
		s.mu.Lock()
		s.cancel = make(chan struct{})
		s.openSessions[id] = true
		s.sessionDirs[id] = append([]string(nil), request.AdditionalDirectories...)
		s.values["mode"] = "ask"
		s.mu.Unlock()
		s.notify("session/update", map[string]any{
			"sessionId": id,
			"update":    map[string]any{"sessionUpdate": "config_option_update", "configOptions": s.configOptions()},
		})
		if cmds := availableCommands(); cmds != nil {
			s.notify("session/update", map[string]any{
				"sessionId": id,
				"update":    map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": cmds},
			})
		}
		s.respond(msg.ID, s.sessionResult(id))
		if os.Getenv("FAKE_ACP_UPDATE_SPAM") == "1" {
			s.spamOnce.Do(func() { go s.spamUpdates() })
		}
	case "session/list":
		// Pages of two, so a client that reads only the first one shows.
		kept := keptSessions()
		var req struct {
			Cursor string `json:"cursor"`
		}
		_ = json.Unmarshal(msg.Params, &req)
		from, _ := strconv.Atoi(req.Cursor)
		to := min(from+2, len(kept))
		page := map[string]any{"sessions": append([]keptSession{}, kept[min(from, to):to]...)}
		if to < len(kept) {
			page["nextCursor"] = strconv.Itoa(to)
		}
		s.respond(msg.ID, page)
	case "_session/read":
		trace("session_read")
		id, replay := keptReplay(msg.Params)
		for _, update := range replay {
			s.notify("session/update", map[string]any{"sessionId": id, "update": update})
		}
		s.respond(msg.ID, map[string]any{})
	case "session/load", "session/resume":
		traceSessionPrompt(msg.Method, msg.Params)
		if os.Getenv("FAKE_ACP_REJECT_LOAD") == "1" {
			s.write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32602, "message": "invalid system prompt"}})
			return
		}
		// Resume echoes the requested id, like an agent that owns its
		// sessions; it also becomes the id subsequent updates carry.
		var req struct {
			SessionID             string      `json:"sessionId"`
			MCPServers            []mcpServer `json:"mcpServers"`
			AdditionalDirectories []string    `json:"additionalDirectories"`
		}
		_ = json.Unmarshal(msg.Params, &req)
		s.mu.Lock()
		if os.Getenv("FAKE_ACP_STICKY_MCP") != "1" || !s.openSessions[req.SessionID] {
			s.mcp = map[string]mcpServer{}
		}
		for _, server := range req.MCPServers {
			s.mcp[server.Name] = server
		}
		if req.SessionID != "" {
			s.current = req.SessionID
		}
		id := s.current
		if id != "" {
			s.openSessions[id] = true
			s.sessionDirs[id] = append([]string(nil), req.AdditionalDirectories...)
		}
		s.mu.Unlock()
		if msg.Method == "session/resume" && os.Getenv("FAKE_ACP_RESUME_SYNC") == "1" {
			// A v1 resume does not replay history. Early activity here models
			// live session synchronization, which the client must not mistake
			// for load replay.
			s.update(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "resume-sync", "content": map[string]any{"type": "text", "text": "live resume sync must survive"}})
		}
		replay := os.Getenv("FAKE_ACP_LOAD_REPLAY")
		if msg.Method == "session/load" && replay == "1" {
			// ACP v1 replays the retained conversation before answering load.
			// The runtime must treat these frames as restoration noise, not as
			// agent-started work.
			s.update(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "replayed-message", "content": map[string]any{"type": "text", "text": "replayed history must not come back"}})
			s.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "replayed-tool", "title": "Replayed tool", "name": "read", "kind": "read", "status": "in_progress"})
			s.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "replayed-tool", "status": "completed"})
			s.update(map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []any{
				map[string]any{"name": "replay-control", "description": "Proves replay reached the client"},
			}})
		}
		if msg.Method == "session/load" {
			kept, updates := keptReplay(msg.Params)
			send := func() {
				for _, update := range updates {
					s.notify("session/update", map[string]any{"sessionId": kept, "update": update})
				}
			}
			if replay == "late" {
				defer func() { go send() }()
			} else {
				send()
			}
		}
		s.respond(msg.ID, s.sessionResult(id))
		if msg.Method == "session/load" && replay == "late" && os.Getenv("FAKE_ACP_HISTORY") == "" {
			// Agents that do not wait for their replay answer load first and
			// stream the retained conversation after it, for a while.
			go func() {
				s.update(map[string]any{"sessionUpdate": "user_message_chunk", "messageId": "replayed-user", "content": map[string]any{"type": "text", "text": "an old question"}})
				for range 10 {
					time.Sleep(50 * time.Millisecond)
					s.update(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "replayed-message", "content": map[string]any{"type": "text", "text": "replayed history must not come back"}})
				}
				s.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "replayed-tool", "title": "Replayed tool", "name": "read", "kind": "read", "status": "in_progress"})
				s.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "replayed-tool", "status": "completed"})
				s.update(map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []any{
					map[string]any{"name": "replay-control", "description": "Proves replay reached the client"},
				}})
			}()
		}
	case "session/set_config_option":
		var req struct {
			ConfigID string `json:"configId"`
			Value    any    `json:"value"`
		}
		_ = json.Unmarshal(msg.Params, &req)
		trace(fmt.Sprintf("config %s %v", req.ConfigID, req.Value))
		if req.ConfigID == "model" && os.Getenv("FAKE_ACP_REJECT_COMPOSITE_MODEL") == "1" {
			if v, _ := req.Value.(string); strings.Contains(v, "[") {
				s.write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32602, "message": "invalid composite model id"}})
				return
			}
		}
		if req.ConfigID == "model" {
			if v, _ := req.Value.(string); v != "" && v == os.Getenv("FAKE_ACP_REFUSE_MODEL") {
				s.write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32602, "message": "model refused"}})
				return
			}
		}
		if os.Getenv("FAKE_ACP_REFUSE_CONFIG") == req.ConfigID {
			s.write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32602, "message": "config value rejected"}})
			return
		}
		s.mu.Lock()
		s.values[req.ConfigID] = req.Value
		if req.ConfigID == "model" {
			s.modelSet = true
		}
		if req.ConfigID == "model" && os.Getenv("FAKE_ACP_SPLIT_MODELS") == "1" {
			// A variant pick writes its level into thought_level; the plain
			// base pick leaves the level where it is.
			if v, _ := req.Value.(string); v != "fake-base" {
				if level, ok := strings.CutPrefix(v, "fake-base-"); ok {
					s.values["thought_level"] = level
				}
			}
		}
		if req.ConfigID == "model" && os.Getenv("FAKE_ACP_MODEL_RESETS_EFFORT") == "1" {
			// Emulate agents whose model value implies an effort level (like
			// Devin's swe-2-high): picking a model resets effort to its default.
			s.values["effort"] = "low"
		}
		s.mu.Unlock()
		options := s.configOptions()
		if os.Getenv("FAKE_ACP_PARTIAL_CONFIG") == "1" {
			// Emulate agents that answer a write with the entry it changed and
			// nothing else — the response is not the offered list.
			options = nil
			for _, o := range s.configOptions() {
				if m, ok := o.(map[string]any); ok && m["id"] == req.ConfigID {
					options = append(options, m)
				}
			}
		}
		s.respond(msg.ID, map[string]any{"configOptions": options})
	case "session/set_mode":
		var req struct {
			ModeID string `json:"modeId"`
		}
		_ = json.Unmarshal(msg.Params, &req)
		trace("set_mode " + req.ModeID)
		s.mu.Lock()
		s.values["mode"] = req.ModeID
		s.mu.Unlock()
		s.respond(msg.ID, map[string]any{})
		s.update(map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": req.ModeID})
	case "_session/steering":
		var p struct {
			Prompt []struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				MIMEType string `json:"mimeType"`
				Data     string `json:"data"`
			} `json:"prompt"`
		}
		_ = json.Unmarshal(msg.Params, &p)
		trace("steering_blocks " + strconv.Itoa(len(p.Prompt)))
		var textBuilder strings.Builder
		for _, block := range p.Prompt {
			textBuilder.WriteString(block.Text)
			if block.Type == "image" && block.Data != "" {
				trace("steering_image " + block.MIMEType)
			}
		}
		text := strings.TrimSpace(strings.ReplaceAll(textBuilder.String(), "\n", " "))
		trace("steering " + text)
		switch {
		case os.Getenv("FAKE_ACP_STEER_DROP") == "1":
			// Accept but produce nothing — the dropped-steer case.
		case os.Getenv("FAKE_ACP_STEER_TOOL") == "1":
			s.update(map[string]any{
				"sessionUpdate": "tool_call", "toolCallId": "steer-tool-1",
				"title": "Check the request", "name": "read", "kind": "read", "status": "completed",
			})
		default:
			s.update(map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"messageId":     "steer",
				"content":       map[string]any{"type": "text", "text": "saw-steer: " + text},
			})
		}
		s.respond(msg.ID, map[string]any{"outcome": "injected"})
	case "session/close", "session/delete":
		trace("session_" + strings.TrimPrefix(msg.Method, "session/"))
		var req struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(msg.Params, &req)
		s.mu.Lock()
		id := req.SessionID
		if id == "" {
			id = s.current
		}
		delete(s.openSessions, id)
		s.mu.Unlock()
		s.respond(msg.ID, map[string]any{})
	case "quota/status":
		s.mu.Lock()
		open := len(s.openSessions) > 0
		s.mu.Unlock()
		if open {
			// A live session refreshes the usage: the answer is the
			// current one and becomes the remembered snapshot.
			answer := quotaAnswer()
			s.mu.Lock()
			s.lastQuota = answer
			s.mu.Unlock()
			s.respond(msg.ID, answer)
			return
		}
		// No live session: the real agent repeats its last snapshot, or
		// an empty one when nothing was ever read.
		s.mu.Lock()
		remembered := s.lastQuota
		s.mu.Unlock()
		if remembered == nil {
			remembered = json.RawMessage(`{"pools":[]}`)
		}
		s.respond(msg.ID, remembered)
	case "auth/status":
		if os.Getenv("FAKE_ACP_AUTH_STATUS_ERR") == "1" {
			s.write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32603, "message": "auth status unavailable"}})
			return
		}
		if state := strings.TrimSpace(os.Getenv("FAKE_ACP_AUTH_STATE")); state != "" {
			s.respond(msg.ID, map[string]any{"state": state})
			return
		}
		s.mu.Lock()
		authed := s.authed
		s.mu.Unlock()
		if os.Getenv("FAKE_ACP_AUTH") == "1" && !authed {
			s.respond(msg.ID, map[string]any{"state": "unauthenticated"})
			return
		}
		s.respond(msg.ID, map[string]any{
			"state": "authenticated",
			"accounts": []any{map[string]any{
				"label": "Claude Pro", "active": true,
				"_meta": map[string]any{"claudeCode": map[string]any{"kind": "account", "plan": "pro"}},
			}},
		})

	}
}

// quotaEnabled reports whether this agent advertises quota/status and
// auth/status — FAKE_ACP_QUOTA's JSON answer, or FAKE_ACP_QUOTA_FILE's
// file read fresh on every call.
func quotaEnabled() bool {
	return os.Getenv("FAKE_ACP_QUOTA") != "" || os.Getenv("FAKE_ACP_QUOTA_FILE") != ""
}

// quotaAnswer is the quota/status payload: the file's current contents
// when FAKE_ACP_QUOTA_FILE is set, FAKE_ACP_QUOTA's JSON otherwise, and
// an empty pools list when neither names an answer.
func quotaAnswer() json.RawMessage {
	if file := os.Getenv("FAKE_ACP_QUOTA_FILE"); file != "" {
		if raw, err := os.ReadFile(file); err == nil {
			return json.RawMessage(raw)
		}
		return json.RawMessage(`{"pools":[]}`)
	}
	if raw := os.Getenv("FAKE_ACP_QUOTA"); raw != "" {
		return json.RawMessage(raw)
	}
	return json.RawMessage(`{"pools":[]}`)
}

// configOptions is the session's option list minus its model surface when
// FAKE_ACP_NO_MODELS=1 — the signed-out shape of an agent that opens a
// session but offers nothing to pick.
func (s *server) configOptions() []any {
	options := s.configOptionsAll()
	if os.Getenv("FAKE_ACP_NO_MODELS") != "1" {
		return options
	}
	kept := options[:0]
	for _, o := range options {
		if m, ok := o.(map[string]any); ok && m["category"] == "model" {
			continue
		}
		kept = append(kept, o)
	}
	return kept
}

func (s *server) configOptionsAll() []any {
	s.mu.Lock()
	defer s.mu.Unlock()
	// A boolean option exists so the client's non-select path is exercised:
	// its value is a bool on the wire, not a choice string.
	strict, _ := s.values["strict"].(bool)
	options := []any{
		map[string]any{
			"id": "model", "name": "Model", "category": "model", "type": "select",
			"currentValue": s.values["model"], "options": []any{
				map[string]any{"value": "fake-fast", "name": "Fake Fast"},
				map[string]any{"value": "fake-smart", "name": "Fake Smart"},
			},
		},
	}
	if os.Getenv("FAKE_ACP_SPLIT_MODELS") == "1" {
		// agy's split surface: the config model list names only the base
		// model, pinned whatever was picked, while the variant a pick names
		// lives in a thought_level option the model set moves.
		options[0] = map[string]any{
			"id": "model", "name": "Model", "category": "model", "type": "select",
			"currentValue": "fake-base", "options": []any{
				map[string]any{"value": "fake-base", "name": "Fake Base"},
			},
		}
		level, _ := s.values["thought_level"].(string)
		if level == "" {
			level = "high"
		}
		options = append(options, map[string]any{
			"id": "thought_level", "name": "Thought level", "category": "thought_level", "type": "select",
			"currentValue": level, "options": []any{
				map[string]any{"value": "low", "name": "Low"},
				map[string]any{"value": "medium", "name": "Medium"},
				map[string]any{"value": "high", "name": "High"},
				map[string]any{"value": "xhigh", "name": "XHigh"},
			},
		})
	}
	if os.Getenv("FAKE_ACP_COMPOSITE_MODELS") == "1" {
		options = []any{
			map[string]any{
				"id": "model", "name": "Model", "category": "model", "type": "select",
				"currentValue": s.values["model"], "options": []any{
					map[string]any{"value": "fake-smart", "name": "Fake Smart"},
					map[string]any{"value": "fake-smart[max]", "name": "Fake Smart Max"},
				},
			},
			map[string]any{"id": "reasoning_effort", "name": "Reasoning effort", "category": "thought_level", "type": "select", "currentValue": s.values["reasoning_effort"], "options": []any{
				map[string]any{"value": "low", "name": "Low"}, map[string]any{"value": "max", "name": "Max"},
			}},
		}
	}
	if os.Getenv("FAKE_ACP_GROUP_MODELS") == "1" {
		options[0] = map[string]any{
			"id": "model", "name": "Model", "category": "model", "type": "select",
			"currentValue": s.values["model"], "options": []any{
				map[string]any{"value": "default[]", "name": "Default"},
				map[string]any{"value": "claude-opus-5-5[context=300k,effort=medium,fast=false]", "name": "Opus Medium"},
				map[string]any{"value": "claude-opus-5-5[context=300k,effort=max,fast=true]", "name": "Opus Max"},
				map[string]any{"value": "claude-opus-5-5-max-fast", "name": "Opus Max Fast"},
				map[string]any{"value": "gpt-6.2-sol", "name": "Sol"},
				map[string]any{"value": "gpt-6.2-sol[high]", "name": "Sol High"},
			},
		}
		options = append(options, map[string]any{"id": "reasoning_effort", "name": "Reasoning effort", "category": "thought_level", "type": "select", "currentValue": s.values["reasoning_effort"], "options": []any{
			map[string]any{"value": "low", "name": "Low"}, map[string]any{"value": "high", "name": "High"},
		}})
	}
	if os.Getenv("FAKE_ACP_DYNAMIC_CONFIG") == "1" || os.Getenv("FAKE_ACP_MODEL_RESETS_EFFORT") == "1" || os.Getenv("FAKE_ACP_EFFORT_AFTER_MODEL") == "1" {
		effort := []any{
			map[string]any{"value": "low", "name": "Low"},
			map[string]any{"value": "high", "name": "High"},
		}
		if os.Getenv("FAKE_ACP_DYNAMIC_CONFIG") == "1" {
			effort = effort[:1]
			if s.values["model"] == "fake-smart" {
				effort = append(effort, map[string]any{"value": "high", "name": "High"})
			}
		}
		// Codex gates reasoning_effort on the current model: the option
		// exists only once a model pick resolved (B-038).
		if os.Getenv("FAKE_ACP_EFFORT_AFTER_MODEL") != "1" || s.modelSet {
			current := s.values["effort"]
			if current == nil {
				current = "low"
			}
			options = append(options, map[string]any{"id": "effort", "name": "Effort", "category": "thought_level", "type": "select", "currentValue": current, "options": effort})
		}
	}
	if os.Getenv("FAKE_ACP_LADDER") == "1" {
		// A chain that always materializes the next rung when the previous
		// one resolves — exercises the bounded retry that must stop anyway.
		options = append(options, map[string]any{"id": "ladder", "name": "Ladder", "type": "select",
			"currentValue": s.values["ladder"], "options": []any{
				map[string]any{"value": "a", "name": "A"},
				map[string]any{"value": "b", "name": "B"},
			}})
		prev := "ladder"
		for k := 1; k <= 5 && s.values[prev] != nil; k++ {
			id := fmt.Sprintf("ladder%d", k)
			options = append(options, map[string]any{"id": id, "name": "Ladder " + id, "type": "select",
				"currentValue": s.values[id], "options": []any{
					map[string]any{"value": "a", "name": "A"},
					map[string]any{"value": "b", "name": "B"},
				}})
			prev = id
		}
	}
	if s.legacy {
		return options
	}
	options = append(options, map[string]any{"id": "strict", "name": "Strict mode", "category": "behavior", "type": "boolean", "currentValue": strict})
	// Codex's fast-mode gate: a boolean option offered only when the client
	// advertised session.configOptions.boolean in its capabilities.
	if os.Getenv("FAKE_ACP_BOOL_WHEN_CAP") == "1" {
		if sess, _ := s.clientCaps["session"].(map[string]any); sess != nil {
			if co, _ := sess["configOptions"].(map[string]any); co != nil && co["boolean"] != nil {
				options = append(options, map[string]any{"id": "cap_bool", "name": "Cap bool", "type": "boolean", "currentValue": s.values["cap_bool"]})
			}
		}
	}
	bypassID := os.Getenv("FAKE_ACP_BYPASS_MODE_ID")
	if bypassID == "" {
		bypassID = "bypass"
	}
	if os.Getenv("FAKE_ACP_MODES") == "none" {
		// An agent that offers no mode option at all — nothing an
		// always-ask proof could pin.
		return options
	}
	choices := []any{
		map[string]any{"value": "ask", "name": "Ask"},
		map[string]any{"value": "accept-edits", "name": "Code"},
		map[string]any{"value": bypassID, "name": "Bypass permissions"},
	}
	if raw := strings.TrimSpace(os.Getenv("FAKE_ACP_MODE_CHOICES")); raw != "" {
		// A test-named mode list, e.g. "plan,ask" for an agent whose most
		// restrictive offered mode is plan.
		choices = nil
		for v := range strings.SplitSeq(raw, ",") {
			if v = strings.TrimSpace(v); v != "" {
				choices = append(choices, map[string]any{"value": v, "name": v})
			}
		}
	}
	mode := map[string]any{
		"id": "mode", "name": "Session Mode", "category": "mode", "type": "select",
		"currentValue": s.values["mode"], "options": choices,
	}
	return append([]any{mode}, options...)
}

// startPrompt records dispatch in stdin order before the worker can race with
// the next session/cancel notification.
func (s *server) startPrompt(msg message, cancel chan struct{}) {
	var p struct {
		SessionID string `json:"sessionId"`
		Prompt    []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"prompt"`
	}
	_ = json.Unmarshal(msg.Params, &p)
	trace(fmt.Sprintf("prompt_start %s %s", msg.ID, promptText(p.Prompt)))
	types := make([]string, 0, len(p.Prompt))
	for _, block := range p.Prompt {
		types = append(types, block.Type)
	}
	trace("prompt_blocks " + strings.Join(types, ","))
	if raw, err := json.Marshal(p.Prompt); err == nil {
		trace("prompt_blocks_json " + string(raw))
	}
	if os.Getenv("FAKE_ACP_PROMPT_LOG") != "" {
		blocks := make([]string, 0, len(p.Prompt))
		for _, block := range p.Prompt {
			blocks = append(blocks, block.Text)
		}
		promptLog(map[string]any{"event": "prompt", "sessionId": p.SessionID, "blocks": blocks})
	}
	go func() {
		defer s.setBusy(false)
		s.prompt(msg.ID, p.SessionID, p.Prompt, cancel)
	}()
}

func (s *server) prompt(id json.RawMessage, sessionID string, prompt []struct {
	Type string `json:"type"`
	Text string `json:"text"`
}, cancel chan struct{}) {
	if msg := strings.TrimSpace(os.Getenv("FAKE_ACP_PROMPT_ERROR")); msg != "" {
		s.write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{
			"code": -32603, "message": msg,
		}})
		return
	}
	var text strings.Builder
	for _, p := range prompt {
		if p.Text != "" {
			text.WriteString(p.Text)
		}
	}
	// Only the owner's own block counts: a recap of an earlier failed
	// prompt quotes the marker and must not fail the retry.
	if len(prompt) > 0 && strings.Contains(prompt[len(prompt)-1].Text, "prompt-fails") {
		s.write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{
			"code": -32603, "message": "this prompt fails on purpose",
		}})
		return
	}
	if len(prompt) > 0 && strings.Contains(prompt[len(prompt)-1].Text, "session-lost-test") {
		// The session existed for session/new but the agent no longer has
		// it: reports first, then the unknown-session answer a real agent
		// gives (-32002), so the turn's records must survive the clear.
		s.update(map[string]any{"sessionUpdate": "usage_update", "used": 640, "size": 200000})
		s.update(map[string]any{"sessionUpdate": "session_info_update", "title": "Session lost title"})
		s.write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{
			"code": -32002, "message": "session not found",
		}})
		return
	}
	// The owner's own block is the last text-bearing one: standing-context
	// blocks the harness prepends must not hide the command.
	ownerText := ""
	for _, p := range slices.Backward(prompt) {
		if t := strings.TrimSpace(p.Text); t != "" {
			ownerText = t
			break
		}
	}
	switch ownerText {
	case "/compact-ok":
		s.update(map[string]any{"sessionUpdate": "compaction_update", "compactionId": "cmp-1", "status": "in_progress"})
		s.update(map[string]any{"sessionUpdate": "compaction_update", "compactionId": "cmp-1", "status": "completed"})
		s.chunk("compacted")
		s.respond(id, map[string]any{"stopReason": "end_turn"})
		return
	case "/compact-fail":
		s.update(map[string]any{"sessionUpdate": "compaction_update", "compactionId": "cmp-2", "status": "in_progress"})
		s.update(map[string]any{"sessionUpdate": "compaction_update", "compactionId": "cmp-2", "status": "failed"})
		s.chunk("failed")
		s.respond(id, map[string]any{"stopReason": "end_turn"})
		return
	}
	if strings.Contains(text.String(), "terminal-hang-test") {
		s.hangDemo(id, sessionID)
		return
	}
	if strings.Contains(text.String(), "terminal-env-test") {
		s.terminalEnvDemo(id, sessionID)
		return
	}
	if strings.Contains(text.String(), "timeline-terminal-test") || strings.Contains(text.String(), "timeline-background-test") {
		s.terminalDemo(id, sessionID, strings.Contains(text.String(), "timeline-background-test"))
		return
	}
	if v := os.Getenv("FAKE_ACP_ELICIT"); v != "" {
		s.elicitDemo(id, sessionID, v)
		return
	}
	if strings.Contains(text.String(), "elicit-demo") {
		variant := "form"
		if strings.Contains(text.String(), "elicit-demo url") {
			variant = "url"
		} else if strings.Contains(text.String(), "elicit-demo broken") {
			variant = "broken"
		}
		s.elicitDemo(id, sessionID, variant)
		return
	}
	if strings.Contains(text.String(), "sparse-update") {
		// What opencode does after a model change: an authoritative
		// config_option_update that names only what changed. The list is
		// the whole offered surface now — everything it omits is gone.
		s.mu.Lock()
		modelOnly := []any{
			map[string]any{
				"id": "model", "name": "Model", "category": "model", "type": "select",
				"currentValue": s.values["model"], "options": []any{
					map[string]any{"value": "fake-fast", "name": "Fake Fast"},
					map[string]any{"value": "fake-smart", "name": "Fake Smart"},
				},
			},
		}
		s.mu.Unlock()
		s.notify("session/update", map[string]any{
			"sessionId": sessionID,
			"update":    map[string]any{"sessionUpdate": "config_option_update", "configOptions": modelOnly},
		})
		s.chunk("options shrunk")
		s.respond(id, map[string]any{"stopReason": "end_turn"})
		return
	}
	if strings.Contains(text.String(), "fail-after-text-test") {
		// Partial answer, then the upstream dies: the turn's report is the
		// text it managed to write before the failure.
		s.chunk("partial answer that broke off")
		s.write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{
			"code": -32603, "message": "upstream died mid-answer",
		}})
		return
	}
	if strings.Contains(text.String(), "fs-demo") {
		s.fsDemo(id, sessionID)
		return
	}
	if strings.Contains(text.String(), "Hand off the proof task to the sidekick, then read its room journal before finishing this turn.") {
		s.fusionProofDemo(id, sessionID)
		return
	}
	if strings.Contains(text.String(), "ROOM_STORE_PROOF_TASK") || strings.Contains(text.String(), "room-store-read-test") {
		s.roomStoreReadDemo(id, sessionID)
		return
	}
	// The owner's words are the last block; the app's context comes before it.
	var said string
	if len(prompt) > 0 {
		said = prompt[len(prompt)-1].Text
	}
	if rest, ok := strings.CutPrefix(strings.TrimSpace(said), "mcp-call "); ok {
		s.mcpDemo(id, rest)
		return
	}
	if strings.Contains(text.String(), "mode-switch-test") {
		s.modeSwitchDemo(id, sessionID)
		return
	}
	toolDelay := 400 * time.Millisecond
	if strings.Contains(text.String(), "slow") {
		toolDelay = 4 * time.Second
	}
	if strings.Contains(text.String(), "after-tools-two-tools") {
		s.toolsDemo(id, cancel, false, toolDelay)
		return
	}
	if strings.Contains(text.String(), "after-tools-ignore-cancel") {
		s.toolsDemo(id, cancel, true, toolDelay)
		return
	}
	if strings.Contains(text.String(), "after-tools-no-tools") {
		s.noToolsDemo(id, cancel)
		return
	}
	if strings.Contains(text.String(), "after-tools-permission") {
		s.permissionDemo(id, sessionID, cancel)
		return
	}
	if strings.Contains(text.String(), "learned-skill-e2e") {
		s.learnedSkillDemo(id, sessionID)
		return
	}
	if strings.Contains(text.String(), "info-demo") {
		s.infoDemo(id)
		return
	}
	if strings.Contains(text.String(), "no-reply-test") {
		s.noReplyDemo(id, sessionID)
		return
	}
	if strings.Contains(text.String(), "send-media-test") {
		s.mediaDemo(id, text.String())
		return
	}
	if strings.Contains(text.String(), "cut-work-test") {
		// Work that stops in the middle of a call, for a server that dies now.
		s.chunk("I'll run the tests first.\n\nThen I'll look at the total.")
		s.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "cut-1", "title": "npm test", "name": "Bash", "kind": "execute", "status": "in_progress", "rawInput": map[string]any{"command": "npm test"}})
		<-cancel
		s.respond(id, map[string]any{"stopReason": "cancelled"})
		return
	}
	if strings.Contains(text.String(), "steer-hold") {
		s.chunk("working ")
		select {
		case <-cancel:
			s.respond(id, map[string]any{"stopReason": "cancelled"})
		case <-time.After(4 * time.Second):
			s.chunk("finished ")
			s.respond(id, map[string]any{"stopReason": "end_turn"})
		}
		return
	}
	if strings.Contains(text.String(), "steer-quiet-hold") {
		s.chunk("working ")
		select {
		case <-cancel:
			s.respond(id, map[string]any{"stopReason": "cancelled"})
		case <-time.After(4 * time.Second):
			s.respond(id, map[string]any{"stopReason": "end_turn"})
		}
		return
	}
	if strings.Contains(text.String(), "segment-reasons-test") {
		s.reasonsDemo(id)
		return
	}
	if strings.Contains(text.String(), "no-usage-test") {
		s.noUsageDemo(id)
		return
	}
	if strings.Contains(text.String(), "batch-answer-test") {
		s.batchAnswerDemo(id)
		return
	}
	if strings.Contains(text.String(), "v2-message-test") {
		s.v2MessageDemo(id)
		return
	}
	s.update(map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{
		"type": "text", "text": "The fake agent received the prompt and is checking a safe path before acting.",
	}})
	s.update(map[string]any{"sessionUpdate": "plan", "entries": []any{
		map[string]any{"title": "Understand the request", "status": "completed"},
		map[string]any{"title": "Inspect the workspace", "status": "in_progress"},
		map[string]any{"title": "Reply with a summary", "status": "pending"},
	}})
	s.update(map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": "fake-tool-1", "title": "Read workspace files",
		"name": "read", "kind": "read", "status": "pending",
		"rawInput":  map[string]any{"path": "."},
		"locations": []any{map[string]any{"path": "workspace/README.md"}},
	})
	select {
	case <-cancel:
		s.respond(id, map[string]any{"stopReason": "cancelled"})
		return
	case <-time.After(120 * time.Millisecond):
	}
	option := s.askPermission(sessionID, fakeTool{id: "fake-tool-1", title: "Read workspace files", name: "read", kind: "read"})
	if option == "" {
		s.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "fake-tool-1", "status": "failed", "rawOutput": map[string]any{"error": "permission denied"}})
		s.chunk("I did not get permission to inspect the workspace, so I stopped there.")
		s.respond(id, map[string]any{"stopReason": "end_turn"})
		return
	}
	s.update(map[string]any{
		"sessionUpdate": "tool_call_update", "toolCallId": "fake-tool-1", "status": "completed",
		"rawOutput": map[string]any{"files": []string{"README.md", "AGENTS.md"}, "note": "read-only inspection"},
		"content":   []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "README.md\nAGENTS.md"}}},
	})
	s.update(map[string]any{"sessionUpdate": "plan", "entries": []any{
		map[string]any{"title": "Understand the request", "status": "completed"},
		map[string]any{"title": "Inspect the workspace", "status": "completed"},
		map[string]any{"title": "Reply with a summary", "status": "in_progress"},
	}})
	answer := "I inspected the workspace safely. The fake agent saw README.md and AGENTS.md. " +
		"If you asked for a demo, this is the demo: NusaShell streams thoughts, tools and approvals to web, while chat channels only receive this final digest."
	if strings.Contains(strings.ToLower(text.String()), "poem") {
		answer = "A quiet tide writes silver on the shore,\nAnd NusaShell answers, asking nothing more."
	}
	for word := range strings.FieldsSeq(answer) {
		select {
		case <-cancel:
			s.respond(id, map[string]any{"stopReason": "cancelled"})
			return
		case <-time.After(35 * time.Millisecond):
		}
		s.chunk(word + " ")
	}
	s.update(map[string]any{"sessionUpdate": "usage_update", "used": 1280, "size": 200000})
	s.update(map[string]any{"sessionUpdate": "plan", "entries": []any{
		map[string]any{"title": "Understand the request", "status": "completed"},
		map[string]any{"title": "Inspect the workspace", "status": "completed"},
		map[string]any{"title": "Reply with a summary", "status": "completed"},
	}})
	s.respond(id, map[string]any{"stopReason": "end_turn", "usage": map[string]any{
		"totalTokens": 1280, "inputTokens": 1180, "outputTokens": 100,
	}})
}

// noUsageDemo streams a chunked answer and answers the prompt without usage —
// what an agent like Claude Code does, and what the telemetry estimate covers.
func (s *server) noUsageDemo(id json.RawMessage) {
	for word := range strings.FieldsSeq("The quick brown fox jumps over the lazy dog and keeps running until the very end of this short sentence") {
		time.Sleep(20 * time.Millisecond)
		s.chunk(word + " ")
	}
	s.respond(id, map[string]any{"stopReason": "end_turn"})
}

// batchAnswerDemo sends the whole answer as one chunk: a single visible-text
// update, so no speed can be measured from it.
func (s *server) batchAnswerDemo(id json.RawMessage) {
	s.chunk("The whole answer arrived at once in a single chunk, so its speed cannot be measured.")
	s.respond(id, map[string]any{"stopReason": "end_turn"})
}

// v2MessageDemo answers the way an ACP v2 agent may: whole-message updates
// upserted by messageId and the tagged plan update instead of a chunk stream.
// The answer is sent three times under one id — first whole, then longer, then
// shorter — so the reply must hold only the last text, once.
func (s *server) v2MessageDemo(id json.RawMessage) {
	send := func(update map[string]any) {
		if body, err := json.Marshal(update); err == nil {
			trace("v2_update " + string(body))
		}
		s.update(update)
	}
	plan := func(status string) map[string]any {
		return map[string]any{"type": "items", "planId": "plan-1",
			"entries": []any{map[string]any{"content": "Answer in whole messages", "status": status}}}
	}
	send(map[string]any{"sessionUpdate": "plan_update", "plan": plan("in_progress")})
	send(map[string]any{"sessionUpdate": "agent_thought", "messageId": "thought-1", "content": []any{
		map[string]any{"type": "text", "text": "The whole-message form needs no chunk stream."},
	}})
	send(map[string]any{"sessionUpdate": "agent_message", "messageId": "answer-1", "content": []any{
		map[string]any{"type": "text", "text": "A whole message arrives in one update."},
	}})
	time.Sleep(20 * time.Millisecond)
	send(map[string]any{"sessionUpdate": "agent_message", "messageId": "answer-1", "content": []any{
		map[string]any{"type": "text", "text": "A whole message arrives in one update, and a later one can replace it."},
	}})
	time.Sleep(20 * time.Millisecond)
	send(map[string]any{"sessionUpdate": "agent_message", "messageId": "answer-1", "content": []any{
		map[string]any{"type": "text", "text": "Replaced: a whole message replaces what the same id carried."},
	}})
	send(map[string]any{"sessionUpdate": "plan_update", "plan": plan("completed")})
	s.respond(id, map[string]any{"stopReason": "end_turn"})
}

// noReplyDemo is a chat turn that needs no answer: a thought, one completed
// read, then the reserved word in two chunks 300 ms apart.
func (s *server) noReplyDemo(id json.RawMessage, sessionID string) {
	s.update(map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{
		"type": "text", "text": "Nothing here needs an answer.",
	}})
	s.update(map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": "no-reply-read", "title": "Read workspace files",
		"name": "read", "kind": "read", "status": "pending",
		"rawInput":  map[string]any{"path": "."},
		"locations": []any{map[string]any{"path": "workspace/README.md"}},
	})
	option := s.askPermission(sessionID, fakeTool{id: "no-reply-read", title: "Read workspace files", name: "read", kind: "read"})
	if option == "" {
		s.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "no-reply-read", "status": "failed", "rawOutput": map[string]any{"error": "permission denied"}})
		s.chunk("I did not get permission to inspect the workspace, so I stopped there.")
		s.respond(id, map[string]any{"stopReason": "end_turn"})
		return
	}
	s.update(map[string]any{
		"sessionUpdate": "tool_call_update", "toolCallId": "no-reply-read", "status": "completed",
		"rawOutput": map[string]any{"files": []string{"README.md"}, "note": "read-only inspection"},
		"content":   []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "README.md"}}},
	})
	s.chunk("NO_")
	time.Sleep(300 * time.Millisecond)
	s.chunk("REPLY")
	s.respond(id, map[string]any{"stopReason": "end_turn"})
}

// infoDemo sends what an agent says about the session rather than the work:
// its own title for it, a notice, and a context compaction.
func (s *server) infoDemo(id json.RawMessage) {
	s.update(map[string]any{"sessionUpdate": "session_info_update", "title": "Fake agent's own title"})
	s.update(map[string]any{"sessionUpdate": "notice", "severity": "warning", "title": "Heads up", "description": "The fake agent has something to say."})
	s.update(map[string]any{"sessionUpdate": "compaction_update"})
	s.update(map[string]any{"sessionUpdate": "compaction_summary_chunk", "content": map[string]any{"type": "text", "text": "SECRET-SUMMARY"}})
	s.chunk("Done with the info demo.")
	s.respond(id, map[string]any{"stopReason": "end_turn"})
}

// mediaDemo emits a base64 image content block and, if the prompt carried a
// file:// URI, echoes it back inside a markdown link so the bridge can test
// both outbound media paths.
func (s *server) mediaDemo(id json.RawMessage, text string) {
	const pngB64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	// The harness prepends its system prompt, which itself mentions file://
	// as a link form; only the user's own words (from the scenario marker)
	// can name a file to echo back.
	if i := strings.Index(text, "send-media-test"); i > 0 {
		text = text[i:]
	}
	s.chunk("Here is the media you asked for. ")
	s.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{
		"type": "image", "mimeType": "image/png", "data": pngB64, "name": "pixel.png",
	}})
	if i := strings.Index(text, "file://"); i >= 0 {
		ref := strings.TrimRight(strings.Fields(text[i:])[0], ".,;")
		s.chunk(fmt.Sprintf("And a file: [result](%s)", ref))
	}
	s.respond(id, map[string]any{"stopReason": "end_turn"})
}

// toolsDemo announces tools and completes them one at a time. With
// ignoreCancel it never honours session/cancel and answers after a delay.
func (s *server) toolsDemo(id json.RawMessage, cancel chan struct{}, ignoreCancel bool, delay time.Duration) {
	tools := []string{"tool-a", "tool-b"}
	if ignoreCancel {
		tools = tools[:1]
	}
	for _, tid := range tools {
		s.update(map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": tid, "title": "Step " + tid,
			"name": tid, "kind": "read", "status": "pending", "rawInput": map[string]any{},
		})
	}
	for _, tid := range tools {
		time.Sleep(delay)
		s.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": tid, "status": "completed"})
		trace("tool_done " + tid)
	}
	if ignoreCancel {
		time.Sleep(800 * time.Millisecond)
		s.respond(id, map[string]any{"stopReason": "end_turn"})
		return
	}
	for range 300 {
		select {
		case <-cancel:
			s.respond(id, map[string]any{"stopReason": "cancelled"})
			return
		case <-time.After(35 * time.Millisecond):
		}
		s.chunk("lorem ")
	}
	s.respond(id, map[string]any{"stopReason": "end_turn"})
}

// noToolsDemo streams text until cancelled, then answers only after a delay
// and sends one more chunk, which must be attributed to this turn.
func (s *server) noToolsDemo(id json.RawMessage, cancel chan struct{}) {
	s.chunk("early ")
	select {
	case <-cancel:
	case <-time.After(10 * time.Second):
	}
	time.Sleep(400 * time.Millisecond)
	s.chunk("late-chunk ")
	s.respond(id, map[string]any{"stopReason": "cancelled"})
}

// permissionDemo waits on a permission request for one tool and answers with
// the stop reason implied by whether the turn was cancelled.
func (s *server) permissionDemo(id json.RawMessage, sessionID string, cancel chan struct{}) {
	s.update(map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": "tool-a", "title": "Step tool-a",
		"name": "tool-a", "kind": "edit", "status": "pending", "rawInput": map[string]any{},
	})
	s.askPermission(sessionID, fakeTool{id: "tool-a", title: "Step tool-a", name: "tool-a", kind: "edit"})
	select {
	case <-cancel:
		s.respond(id, map[string]any{"stopReason": "cancelled"})
	default:
		s.respond(id, map[string]any{"stopReason": "end_turn"})
	}
}

// traceSessionPrompt records the structured lifecycle request for protocol tests.
func traceSessionPrompt(method string, params json.RawMessage) {
	if os.Getenv("FAKE_ACP_TRACE_SESSION_PROMPT") == "1" {
		trace("lifecycle " + method + " " + string(params))
	}
}

// trace appends one line to $FAKE_ACP_TRACE so tests can assert RPC order.
func trace(line string) {
	path := os.Getenv("FAKE_ACP_TRACE")
	if path == "" {
		return
	}
	traceMu.Lock()
	defer traceMu.Unlock()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintln(f, line)
}

var traceMu sync.Mutex

func promptText(prompt []struct {
	Type string `json:"type"`
	Text string `json:"text"`
}) string {
	var b strings.Builder
	for _, p := range prompt {
		b.WriteString(p.Text)
	}
	return strings.ReplaceAll(b.String(), "\n", " ")
}

// terminalEnvDemo runs a child that reports the exact PATH environment the
// runtime gave terminal/create. The count is part of the output because
// Windows treats PATH spellings case-insensitively and a duplicate is a bug
// even when one copy happens to win.
func (s *server) terminalEnvDemo(id json.RawMessage, sessionID string) {
	exe, err := os.Executable()
	if err != nil {
		s.respond(id, map[string]any{"stopReason": "end_turn"})
		return
	}
	result := s.callClient("terminal/create", map[string]any{"sessionId": sessionID, "command": exe, "args": []string{"--emit-terminal-env"}})
	var terminal struct {
		TerminalID string `json:"terminalId"`
	}
	if json.Unmarshal(result, &terminal) != nil || terminal.TerminalID == "" {
		s.respond(id, map[string]any{"stopReason": "end_turn"})
		return
	}
	s.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "terminal-env", "title": "Inspect terminal PATH", "kind": "execute", "status": "in_progress", "content": []any{map[string]any{"type": "terminal", "terminalId": terminal.TerminalID}}})
	s.callClient("terminal/wait_for_exit", map[string]any{"sessionId": sessionID, "terminalId": terminal.TerminalID})
	s.callClient("terminal/release", map[string]any{"sessionId": sessionID, "terminalId": terminal.TerminalID})
	s.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "terminal-env", "status": "completed"})
	s.chunk("Terminal PATH inspected.")
	s.respond(id, map[string]any{"stopReason": "end_turn"})
}

// terminalDemo exercises the ACP terminal lifecycle for integration tests.
func (s *server) terminalDemo(id json.RawMessage, sessionID string, background bool) {
	s.update(map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "Checking the command."}})
	// Re-exec this binary: prints "first" then "second" after a pause and
	// exits 3, giving the terminal pipeline deterministic output on every
	// platform. A shell command like `sh -c` is not portable to Windows.
	exe, err := os.Executable()
	if err != nil {
		s.respond(id, map[string]any{"stopReason": "end_turn"})
		return
	}
	command, args := exe, []string{"--emit-terminal-demo"}
	result := s.callClient("terminal/create", map[string]any{"sessionId": sessionID, "command": command, "args": args, "outputByteLimit": 4})
	var terminal struct {
		TerminalID string `json:"terminalId"`
	}
	if json.Unmarshal(result, &terminal) != nil || terminal.TerminalID == "" {
		s.respond(id, map[string]any{"stopReason": "end_turn"})
		return
	}
	s.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "terminal-demo", "title": "Run demo command", "kind": "execute", "status": "in_progress", "content": []any{map[string]any{"type": "terminal", "terminalId": terminal.TerminalID}}})
	if background {
		s.chunk("Command continues in the background.")
		s.respond(id, map[string]any{"stopReason": "end_turn"})
		go func() {
			s.callClient("terminal/wait_for_exit", map[string]any{"sessionId": sessionID, "terminalId": terminal.TerminalID})
			s.callClient("terminal/release", map[string]any{"sessionId": sessionID, "terminalId": terminal.TerminalID})
		}()
		return
	}
	s.callClient("terminal/wait_for_exit", map[string]any{"sessionId": sessionID, "terminalId": terminal.TerminalID})
	s.callClient("terminal/release", map[string]any{"sessionId": sessionID, "terminalId": terminal.TerminalID})
	s.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "terminal-demo", "status": "failed"})
	s.chunk("Command finished.")
	s.respond(id, map[string]any{"stopReason": "end_turn"})
}

func (s *server) hangDemo(id json.RawMessage, sessionID string) {
	exe, err := os.Executable()
	if err != nil {
		s.respond(id, map[string]any{"stopReason": "end_turn"})
		return
	}
	result := s.callClient("terminal/create", map[string]any{"sessionId": sessionID, "command": exe, "args": []string{"--emit-terminal-hang"}})
	var terminal struct {
		TerminalID string `json:"terminalId"`
	}
	if json.Unmarshal(result, &terminal) != nil || terminal.TerminalID == "" {
		s.respond(id, map[string]any{"stopReason": "end_turn"})
		return
	}
	wait := s.callClient("terminal/wait_for_exit", map[string]any{"sessionId": sessionID, "terminalId": terminal.TerminalID})
	// The demo never releases on purpose: the cap's enforcement must be
	// what cleans the terminal up, not the agent's good behavior.
	s.chunk(fmt.Sprintf("wait-returned: %v", wait != nil))
	s.respond(id, map[string]any{"stopReason": "end_turn"})
}

type fakeTool struct {
	id, title, name, kind string
}

// newSessionID mints a unique id per session/new, like a real agent that owns
// its sessions. FAKE_ACP_REUSE_SESSION pins one id for every new session — the
// dishonest mode NusaShell's reuse guard has to catch (an agent backend
// attaching its latest session instead of starting fresh).
func (s *server) newSessionID() string {
	if os.Getenv("FAKE_ACP_REUSE_SESSION") == "1" {
		s.mu.Lock()
		s.current = "fake-session"
		s.mu.Unlock()
		return "fake-session"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessionCounter++
	s.current = fmt.Sprintf("fake-session-%d", s.sessionCounter)
	return s.current
}

// sessionID returns the id the latest session call addressed; updates carry
// it so notifications route to the conversation that owns the session.
func (s *server) sessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == "" {
		return "fake-session"
	}
	return s.current
}

func (s *server) sessionResult(sessionID string) map[string]any {
	result := map[string]any{"sessionId": sessionID, "configOptions": s.configOptions()}
	if os.Getenv("FAKE_ACP_SPLIT_MODELS") == "1" {
		result["models"] = map[string]any{
			"availableModels": []any{
				map[string]any{"modelId": "fake-base-high", "name": "Fake Base (High)"},
				map[string]any{"modelId": "fake-base-xhigh", "name": "Fake Base (XHigh)"},
				map[string]any{"modelId": "fake-base-low", "name": "Fake Base (Low)"},
			},
			"currentModelId": "fake-base-high",
		}
	}
	if s.legacy {
		s.mu.Lock()
		current, _ := s.values["mode"].(string)
		s.mu.Unlock()
		result["modes"] = map[string]any{"currentModeId": current, "availableModes": []any{
			map[string]any{"id": "ask", "name": "Ask", "description": "Request permission before making any changes"},
			map[string]any{"id": "accept-edits", "name": "Code", "description": "Write and modify code with full tool access"},
			map[string]any{"id": "bypass", "name": "Bypass permissions", "description": "Runs tools without asking"},
		}}
	}
	return result
}

func (s *server) currentMode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	mode, _ := s.values["mode"].(string)
	return mode
}

func (s *server) modeSwitchDemo(id json.RawMessage, sessionID string) {
	s.update(map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "Two tool calls ahead; checking permission for each."}})
	for _, tool := range []fakeTool{
		{id: "fake-tool-1", title: "Read workspace files", name: "read", kind: "read"},
		{id: "fake-tool-2", title: "Write notes", name: "write_notes", kind: "edit"},
	} {
		s.update(map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": tool.id, "title": tool.title,
			"name": tool.name, "kind": tool.kind, "status": "pending",
			"rawInput": map[string]any{"path": "workspace"},
		})
		if s.currentMode() != "bypass" && s.askPermission(sessionID, tool) == "" {
			s.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": tool.id, "status": "failed", "rawOutput": map[string]any{"error": "permission denied"}})
			s.chunk("Permission was denied, so I stopped.")
			s.respond(id, map[string]any{"stopReason": "end_turn"})
			return
		}
		s.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": tool.id, "status": "completed", "rawOutput": map[string]any{"mode": s.currentMode()}})
	}
	s.chunk("Both tools finished.")
	s.respond(id, map[string]any{"stopReason": "end_turn"})
}

func (s *server) callClient(method string, params any) json.RawMessage {
	return s.callClientWait(method, params, 10*time.Second)
}

// callClientWait is callClient for a request a person answers.
func (s *server) callClientWait(method string, params any, wait time.Duration) json.RawMessage {
	return s.callClientWaitDone(method, params, wait, nil)
}

// callClientWaitDone is callClientWait that also ends early when done
// closes — the sign-in's $/cancel_request channel.
func (s *server) callClientWaitDone(method string, params any, wait time.Duration, done <-chan struct{}) json.RawMessage {
	s.mu.Lock()
	s.nextID++
	id := s.nextID
	ch := make(chan json.RawMessage, 1)
	s.pending[fmt.Sprintf("%d", id)] = ch
	s.mu.Unlock()
	s.write(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	select {
	case result := <-ch:
		return result
	case <-done:
		return nil
	case <-time.After(wait):
		return nil
	}
}

// elicitationURL reports whether the client's initialize advertised
// elicitation url mode — the device-code sign-in only exists then.
func elicitationURL(caps map[string]any) bool {
	elic, _ := caps["elicitation"].(map[string]any)
	v, ok := elic["url"]
	return ok && v != nil
}

// armAuthCancel registers a done channel for the authenticate request id
// so a $/cancel_request can end its sign-in waits.
func (s *server) armAuthCancel(key string) chan struct{} {
	done := make(chan struct{})
	s.mu.Lock()
	s.authCancels[key] = done
	s.mu.Unlock()
	return done
}

func (s *server) disarmAuthCancel(key string) {
	s.mu.Lock()
	delete(s.authCancels, key)
	s.mu.Unlock()
}

// cancelRequest closes the done channel of an in-flight authenticate whose
// raw request id the notification names.
func (s *server) cancelRequest(msg message) {
	var p struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if json.Unmarshal(msg.Params, &p) != nil || len(p.RequestID) == 0 {
		return
	}
	s.mu.Lock()
	done := s.authCancels[string(p.RequestID)]
	delete(s.authCancels, string(p.RequestID))
	s.mu.Unlock()
	if done != nil {
		close(done)
	}
}

// deviceSignIn runs the FAKE_ACP_AUTH_DEVICE sign-in: a sessionless url
// elicitation tied to this authenticate request hands the owner the device
// page, the accept is awaited, then FAKE_ACP_AUTH_DEVICE_DELAY (default
// 3s) passes before the sign-in lands — a $/cancel_request during either
// wait ends it unsigned.
func (s *server) deviceSignIn(msg message) {
	done := s.armAuthCancel(string(msg.ID))
	defer s.disarmAuthCancel(string(msg.ID))
	deviceURL := os.Getenv("FAKE_ACP_AUTH_DEVICE_URL")
	if deviceURL == "" {
		deviceURL = "https://example.test/device"
	}
	raw := s.callClientWaitDone("elicitation/create", map[string]any{
		"mode":          "url",
		"requestId":     msg.ID,
		"elicitationId": "fake-device",
		"url":           deviceURL,
		"message":       "Enter code FAKE-1234",
	}, 10*time.Minute, done)
	var answer struct {
		Action string `json:"action"`
	}
	_ = json.Unmarshal(raw, &answer)
	if raw == nil || answer.Action != "accept" {
		s.write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32603, "message": "device sign-in was not accepted"}})
		return
	}
	delay := 3 * time.Second
	if d, err := time.ParseDuration(strings.TrimSpace(os.Getenv("FAKE_ACP_AUTH_DEVICE_DELAY"))); err == nil && d > 0 {
		delay = d
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-done:
		s.write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32800, "message": "request cancelled"}})
		return
	}
	s.mu.Lock()
	s.authed = true
	s.mu.Unlock()
	fmt.Fprintln(os.Stderr, "fake-acp: signed in")
	s.respond(msg.ID, map[string]any{})
}

func (s *server) askPermission(sessionID string, tool fakeTool) string {
	s.mu.Lock()
	s.nextID++
	reqID := s.nextID
	ch := make(chan json.RawMessage, 1)
	s.pending[fmt.Sprintf("%d", reqID)] = ch
	s.mu.Unlock()
	s.write(map[string]any{
		"jsonrpc": "2.0", "id": reqID, "method": "session/request_permission",
		"params": map[string]any{
			"sessionId": sessionID,
			"toolCall": map[string]any{
				"toolCallId": tool.id, "title": tool.title,
				"name": tool.name, "kind": tool.kind, "status": "pending",
				"rawInput": map[string]any{"path": "workspace"},
			},
			"options": []any{
				map[string]any{"optionId": "allow-once", "name": "Allow once", "kind": "allow_once"},
				map[string]any{"optionId": "allow-always", "name": "Always allow reads", "kind": "allow_always"},
				map[string]any{"optionId": "reject-once", "name": "Reject", "kind": "reject_once"},
			},
		},
	})
	select {
	case raw := <-ch:
		var res struct {
			Outcome struct {
				Outcome  string `json:"outcome"`
				OptionID string `json:"optionId"`
			} `json:"outcome"`
		}
		if json.Unmarshal(raw, &res) != nil {
			return ""
		}
		if res.Outcome.Outcome != "selected" || strings.HasPrefix(res.Outcome.OptionID, "reject") {
			return ""
		}
		return res.Outcome.OptionID
	case <-time.After(10 * time.Minute):
		return ""
	}
}

func (s *server) reasonsDemo(id json.RawMessage) {
	reasons := []string{"reason one", "reason two", "reason three"}
	for i, reason := range reasons {
		s.update(map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"messageId":     fmt.Sprintf("reason-%d", i+1),
			"content":       map[string]any{"type": "text", "text": reason},
		})
		if i < len(reasons)-1 {
			s.update(map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    fmt.Sprintf("seg-tool-%d", i+1),
				"title":         "Step",
				"name":          "read",
				"kind":          "read",
				"status":        "completed",
			})
			if i == 0 {
				time.Sleep(time.Second)
			}
		}
	}
	s.respond(id, map[string]any{"stopReason": "end_turn"})
}

// spamUpdates reports context and title updates on a short interval until
// the process exits — the steady stream a concurrency test needs inside the
// window between a session opening and its first prompt render. FAKE_ACP_UPDATE_SPAM=1.
func (s *server) spamUpdates() {
	for {
		time.Sleep(time.Millisecond)
		s.update(map[string]any{"sessionUpdate": "usage_update", "used": 640, "size": 200000})
		s.update(map[string]any{"sessionUpdate": "session_info_update", "title": "Spammed title"})
	}
}

// promptLog appends one JSON line to FAKE_ACP_PROMPT_LOG when the variable
// names a file; the fake never truncates it, so a test reads the whole run.
func promptLog(entry any) {
	path := os.Getenv("FAKE_ACP_PROMPT_LOG")
	if path == "" {
		return
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(raw, '\n'))
}

func (s *server) update(update map[string]any) {
	s.notify("session/update", map[string]any{"sessionId": s.sessionID(), "update": update})
}

func (s *server) chunk(text string) {
	s.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": text}})
}

// chunkFor is used by multi-session fixtures. The ordinary chunk helper keeps
// the fixture's single-session behavior of tagging the process's current
// session; lead and sidekick prompts can overlap in one process here, so their
// proof output must name the session ACP gave the prompt.
func (s *server) chunkFor(sessionID, text string) {
	s.notify("session/update", map[string]any{"sessionId": sessionID, "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": text}}})
}

func (s *server) notify(method string, params any) {
	s.write(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func (s *server) respond(id json.RawMessage, result any) {
	trace("respond " + string(id))
	s.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (s *server) write(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = s.out.Write(b)
	_ = s.out.WriteByte('\n')
	_ = s.out.Flush()
}

// mcpDemo handles "mcp-call <server> <tool> <json args>": it launches the
// session's MCP server the way a real agent does, calls one tool, and
// replies with the result text.
func (s *server) mcpDemo(id json.RawMessage, rest string) {
	parts := strings.SplitN(rest, " ", 3)
	reply := func(text string) {
		s.chunk(text)
		s.respond(id, map[string]any{"stopReason": "end_turn"})
	}
	if len(parts) < 2 {
		reply("usage: mcp-call <server> <tool> [json]")
		return
	}
	args := "{}"
	if len(parts) == 3 {
		args = parts[2]
	}
	s.mu.Lock()
	cfg, ok := s.mcp[parts[0]]
	s.mu.Unlock()
	if !ok {
		reply("no MCP server " + parts[0] + " in this session")
		return
	}
	cmd := exec.Command(cfg.Command, cfg.Args...)
	cmd.Env = os.Environ()
	for _, e := range cfg.Env {
		cmd.Env = append(cmd.Env, e.Name+"="+e.Value)
	}
	cmd.Stderr = os.Stderr
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		reply("mcp start: " + err.Error())
		return
	}
	defer func() { _ = in.Close(); _ = cmd.Wait() }()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	c, err := mcp.Connect(ctx, pipe{out, in}, "fake-acp", "0.1.0")
	if err != nil {
		reply("mcp connect: " + err.Error())
		return
	}
	res, err := c.Call(ctx, parts[1], json.RawMessage(args))
	if err != nil {
		reply("mcp call: " + err.Error())
		return
	}
	prefix := "mcp result: "
	if res.IsError {
		prefix = "mcp error: "
	}
	images := 0
	for _, c := range res.Content {
		if c.Type == "image" {
			images++
		}
	}
	reply(fmt.Sprintf("%s%s (images: %d)", prefix, res.Text(), images))
}

type pipe struct {
	io.Reader
	w io.WriteCloser
}

func (p pipe) Write(b []byte) (int, error) { return p.w.Write(b) }
func (p pipe) Close() error                { return p.w.Close() }

// fsDemo writes a file through the client, reads it back, checks a sensitive
// write the client must refuse, and probes regular absolute paths outside
// the session folders.
// elicitDemo asks the client for a form (or a URL visit, or a schema the
// card cannot render) and reports the answer it got.
func (s *server) elicitDemo(id json.RawMessage, sessionID string, variant string) {
	params := map[string]any{
		"sessionId": sessionID, "mode": "form", "message": "Which environment should I deploy to?",
		"requestedSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"environment": map[string]any{"type": "string", "title": "Environment", "enum": []string{"staging", "production"}},
				"replicas":    map[string]any{"type": "integer", "title": "Replicas", "minimum": 1, "maximum": 5},
				"notify":      map[string]any{"type": "boolean", "title": "Notify the team"},
				"note":        map[string]any{"type": "string", "title": "Note", "maxLength": 80},
			},
			"required": []string{"environment", "replicas"},
		},
	}
	switch variant {
	case "url":
		params = map[string]any{"sessionId": sessionID, "mode": "url", "message": "Sign in to continue.", "url": "https://example.com/login", "elicitationId": "demo"}
	case "broken":
		// A valid object schema whose property type no card can render —
		// the fallback is the message plus decline.
		params["requestedSchema"] = map[string]any{
			"type":       "object",
			"properties": map[string]any{"pick": map[string]any{"type": "fancypicker", "title": "Pick one"}},
		}
	}
	s.chunk("Asking you first. ")
	raw := s.callClientWait("elicitation/create", params, 10*time.Minute)
	s.chunk("answer: " + string(raw))
	s.respond(id, map[string]any{"stopReason": "end_turn"})
}

// readRoomJournals reads active.jsonl under every additional directory the
// session carries. A test that needs one exact file can still pin it through
// FAKE_ACP_READ_PATH. Every read goes through fs/read_text_file, so the answer
// proves which client-side roots the agent could use.
func (s *server) readRoomJournals(sessionID string) string {
	if path := os.Getenv("FAKE_ACP_READ_PATH"); path != "" {
		raw := s.callClient("fs/read_text_file", map[string]any{"sessionId": sessionID, "path": path})
		var read struct {
			Content string `json:"content"`
		}
		_ = json.Unmarshal(raw, &read)
		return read.Content
	}
	s.mu.Lock()
	dirs := append([]string(nil), s.sessionDirs[sessionID]...)
	s.mu.Unlock()
	var out []string
	for _, dir := range dirs {
		path := filepath.Join(dir, "active.jsonl")
		raw := s.callClient("fs/read_text_file", map[string]any{"sessionId": sessionID, "path": path})
		var read struct {
			Content string `json:"content"`
		}
		_ = json.Unmarshal(raw, &read)
		if read.Content != "" {
			out = append(out, path+": "+read.Content)
		}
	}
	return strings.Join(out, "\n")
}

// roomStoreReadDemo reports the room journal content this session can read.
func (s *server) roomStoreReadDemo(id json.RawMessage, sessionID string) {
	s.chunkFor(sessionID, "room-store-read: "+s.readRoomJournals(sessionID))
	s.respond(id, map[string]any{"stopReason": "end_turn"})
}

// fusionProofDemo is the deterministic fusion end-to-end fixture: hand the
// proof task to the sidekick through the session's fusion MCP server, wait for
// its report, then read every room journal this lead session can reach.
func (s *server) fusionProofDemo(id json.RawMessage, sessionID string) {
	s.mu.Lock()
	cfg, ok := s.mcp["fusion"]
	s.mu.Unlock()
	if !ok {
		s.chunkFor(sessionID, "fusion-proof: no fusion MCP server")
		s.respond(id, map[string]any{"stopReason": "end_turn"})
		return
	}
	cmd := exec.Command(cfg.Command, cfg.Args...)
	cmd.Env = os.Environ()
	for _, e := range cfg.Env {
		cmd.Env = append(cmd.Env, e.Name+"="+e.Value)
	}
	cmd.Stderr = os.Stderr
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		s.chunkFor(sessionID, "fusion-proof mcp start: "+err.Error())
		s.respond(id, map[string]any{"stopReason": "end_turn"})
		return
	}
	defer func() { _ = in.Close(); _ = cmd.Wait() }()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	c, err := mcp.Connect(ctx, pipe{out, in}, "fake-acp", "0.1.0")
	if err != nil {
		s.chunkFor(sessionID, "fusion-proof mcp connect: "+err.Error())
		s.respond(id, map[string]any{"stopReason": "end_turn"})
		return
	}
	res, err := c.Call(ctx, "sidekick", json.RawMessage(`{"message":"ROOM_STORE_PROOF_TASK","wait":true}`))
	report := ""
	if err != nil {
		report = "mcp call: " + err.Error()
	} else {
		report = res.Text()
	}
	s.chunkFor(sessionID, "fusion-proof report: "+report+"\njournals:\n"+s.readRoomJournals(sessionID))
	s.respond(id, map[string]any{"stopReason": "end_turn"})
}

// learnedSkillDemo writes e2e-acp/SKILL.md through the client's
// fs/write_text_file into the session's first additional directory (the
// learned-skills folder), then patches it, to exercise the client-side file
// surface end to end.
func (s *server) learnedSkillDemo(id json.RawMessage, sessionID string) {
	s.mu.Lock()
	dirs := append([]string(nil), s.sessionDirs[sessionID]...)
	s.mu.Unlock()
	root := s.cwd
	for _, d := range dirs {
		if filepath.Base(d) == "skills" {
			root = d
			break
		}
	}
	if root == s.cwd && len(dirs) > 0 {
		root = dirs[len(dirs)-1]
	}
	path := filepath.Join(root, "e2e-acp", "SKILL.md")
	body := "---\nname: e2e-acp\ndescription: E2E ACP learned skill.\n---\n\n# e2e-acp\n\nfirst\n"
	if raw := s.callClient("fs/write_text_file", map[string]any{"sessionId": sessionID, "path": path, "content": body}); raw == nil {
		s.chunk("learned-skill write refused")
	} else {
		patched := strings.Replace(body, "first", "patched", 1)
		s.callClient("fs/write_text_file", map[string]any{"sessionId": sessionID, "path": path, "content": patched})
		s.chunk("learned-skill written+patched " + path)
	}
	s.respond(id, map[string]any{"stopReason": "end_turn"})
}

func (s *server) fsDemo(id json.RawMessage, sessionID string) {
	s.mu.Lock()
	cwd := s.cwd
	s.mu.Unlock()
	path := filepath.Join(cwd, "notes", "hello.txt")
	s.callClient("fs/write_text_file", map[string]any{"sessionId": sessionID, "path": path, "content": "line one\nline two\n"})
	raw := s.callClient("fs/read_text_file", map[string]any{"sessionId": sessionID, "path": path, "line": 2, "limit": 1})
	var read struct {
		Content string `json:"content"`
	}
	_ = json.Unmarshal(raw, &read)
	refused := s.callClient("fs/write_text_file", map[string]any{"sessionId": sessionID, "path": filepath.Join(cwd, ".env"), "content": "X=1"}) == nil
	outside := s.callClient("fs/read_text_file", map[string]any{"sessionId": sessionID, "path": "/etc/hostname"}) == nil
	outwrite := s.callClient("fs/write_text_file", map[string]any{"sessionId": sessionID, "path": filepath.Join(cwd, "..", "ns-outwrite-probe.txt"), "content": "x"}) == nil
	s.chunk(fmt.Sprintf("read: %q env-refused: %v outside-refused: %v outwrite-refused: %v", read.Content, refused, outside, outwrite))
	s.respond(id, map[string]any{"stopReason": "end_turn"})
}
