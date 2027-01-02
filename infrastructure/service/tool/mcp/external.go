package toolmcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/service/mcp"
)

const connectWait = 30 * time.Second

var errServerRemoved = errors.New("the MCP server was removed")

// External is an MCP server the owner added.
type External struct {
	Name      string
	Transport enum.MCPTransport
	Command   string
	Args      []string
	Env       map[string]string
	URL       string
	Headers   map[string]string
	// ThreadEnv names the environment variable that carries the
	// conversation id into a stdio server's process — one child process
	// per room. Empty is the ordinary shared server.
	ThreadEnv string
	// Cwd is the directory a stdio server starts in; "" is NusaShell's own.
	Cwd string
	// Builtin marks one of NusaShell's own contributed servers: it gets
	// no NUSASHELL_WORK marker, so its output can never open a page.
	Builtin bool
}

// ExternalStatus is how one server is doing.
type ExternalStatus struct {
	Name      string `json:"name"`
	Connected bool   `json:"connected"`
	Starting  bool   `json:"starting,omitempty"` // the first connect has not ended yet
	Tools     int    `json:"tools"`
	Error     string `json:"error,omitempty"`
	ErrorKind string `json:"errorKind,omitempty"`
}

// Registry holds the model runtime's external MCP tools. Servers share a
// catalog connection; an opted-in stdio server runs calls in a separate
// connection per conversation. Load replaces the set when the owner changes
// it.
type Registry struct {
	outputs    drepo.ToolOutput
	log        *slog.Logger
	clientName string
	version    string

	mu      sync.RWMutex
	servers map[string]*external
	tools   map[string]dservice.Tool
}

type external struct {
	cfg  External
	ctx  context.Context // ends when the server leaves the set
	stop context.CancelFunc
	dial sync.Mutex // one connect at a time, held for as long as it takes

	mu     sync.Mutex // the fields below; never held across the network
	client *mcp.Client
	listed []mcp.Tool // the tools the last connect listed, for rebuilds
	tools  int
	ready  bool // the first tool list landed; until then the verdict is "starting"
	err    string
	kind   string
	// rooms holds the per-conversation children of a threadEnv server,
	// keyed by conversation id. Only the shared parent lists tools; calls
	// run on the child whose environment names their room.
	rooms map[string]*external
}

// NewRegistry returns an empty registry.
func NewRegistry(outputs drepo.ToolOutput, clientName, version string, log *slog.Logger) *Registry {
	if log == nil {
		log = slog.Default()
	}
	return &Registry{outputs: outputs, clientName: clientName, version: version, log: log.With("component", "mcp"),
		servers: map[string]*external{}, tools: map[string]dservice.Tool{}}
}

// Load swaps in the server set and returns without waiting on the network.
// A server whose launch did not change keeps its connection and verdict; a
// new or changed one reports "starting" — connected:false, no error — until
// its fresh verdict lands. Connects run in the background so the caller —
// an enable request, the watch tick — never blocks on them.
func (r *Registry) Load(ctx context.Context, list []External) {
	bg := context.WithoutCancel(ctx)
	r.mu.Lock()
	old := r.servers
	next := make(map[string]*external, len(list))
	reused := make(map[string]bool, len(list))
	var pending []*external
	for _, cfg := range list {
		if e, ok := old[cfg.Name]; ok && e.reusable(cfg) {
			next[cfg.Name] = e
			reused[cfg.Name] = true
			continue
		}
		e := &external{cfg: cfg}
		e.ctx, e.stop = context.WithCancel(bg)
		next[cfg.Name] = e
		pending = append(pending, e)
	}
	tools := make(map[string]dservice.Tool, len(r.tools))
	for name, t := range r.tools {
		if et, ok := t.(*externalTool); ok && reused[et.server] {
			tools[name] = t
		}
	}
	r.servers, r.tools = next, tools
	r.mu.Unlock()

	for name, e := range old {
		if next[name] != e {
			e.close()
		}
	}
	// Each server on its own: one that hangs must not hold back the tools of
	// the others.
	for _, e := range pending {
		go func() {
			if e.connect(bg, r) == nil {
				e.list(bg)
				r.offer()
			}
		}()
	}
}

// reusable reports whether the live external can carry over to a Load: same
// launch and a connection still up. Anything else reconnects.
func (e *external) reusable(cfg External) bool {
	return sameExternal(e.cfg, cfg) && e.up()
}

func sameExternal(a, b External) bool {
	return a.Name == b.Name && a.Transport == b.Transport && a.Command == b.Command &&
		slices.Equal(a.Args, b.Args) && maps.Equal(a.Env, b.Env) && a.URL == b.URL && maps.Equal(a.Headers, b.Headers) &&
		a.ThreadEnv == b.ThreadEnv && a.Cwd == b.Cwd
}

// list asks a freshly connected server for its tools; its verdict is final
// only after this.
func (e *external) list(ctx context.Context) {
	e.mu.Lock()
	client := e.client
	e.mu.Unlock()
	if client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, connectWait)
	defer cancel()
	listed, err := client.Tools(ctx)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ready = true
	if err != nil {
		e.err, e.kind, e.listed = err.Error(), mcp.ErrorKind(err), nil
		return
	}
	e.err, e.kind, e.listed = "", "", listed
}

// offer rebuilds the offered tools over every server, so name collisions
// resolve the same way whichever server answered first.
func (r *Registry) offer() {
	r.mu.Lock()
	defer r.mu.Unlock()
	tools := make(map[string]dservice.Tool)
	// Sorted server names: two servers whose names sanitize to the same
	// wire name must resolve the collision deterministically — map order
	// would let the plain name rebind to a different server's tool on
	// every reload.
	for _, server := range slices.Sorted(maps.Keys(r.servers)) {
		e := r.servers[server]
		e.mu.Lock()
		listed := e.listed
		e.mu.Unlock()
		count := 0
		for _, t := range listed {
			// The computer server never offers listen — it needs the
			// Mercury host's voice protocol NusaShell does not speak.
			if e.cfg.Name == dservice.ComputerMCPServer && dservice.ComputerToolHidden(t.Name) {
				continue
			}
			name := toolName(e.cfg.Name, t.Name)
			if _, taken := tools[name]; taken {
				// Sanitize+truncate can map two declared names onto one
				// wire name — a deterministic suffix keeps both reachable
				// and stable across restarts instead of one silently
				// overwriting the other in the map.
				sum := sha256.Sum256([]byte(e.cfg.Name + "\x00" + t.Name))
				suffix := "_" + hex.EncodeToString(sum[:])[:6]
				if len(name)+len(suffix) > 64 {
					name = name[:64-len(suffix)]
				}
				name += suffix
			}
			if _, taken := tools[name]; taken {
				r.log.Warn("MCP tool name collision", "server", e.cfg.Name, "tool", t.Name, "name", name)
				continue
			}
			desc := strings.TrimSpace(t.Description)
			if desc == "" {
				desc = t.Name
			}
			sch, err := valueobject.NewToolSchema(name, "["+e.cfg.Name+"] "+desc, t.InputSchema, true, enum.ToolPermissionAgent)
			if err != nil {
				r.log.Warn("MCP tool skipped", "server", e.cfg.Name, "tool", t.Name, "error", err)
				continue
			}
			sch = sch.WithExternalMCPServer(e.cfg.Name, e.cfg.Transport).WithMCPTool(t.Name)
			tools[name] = &externalTool{reg: r, server: e.cfg.Name, name: t.Name, schema: sch}
			count++
		}
		e.mu.Lock()
		e.tools = count
		e.mu.Unlock()
	}
	r.tools = tools
}

// Tool finds an offered tool.
func (r *Registry) Tool(name string) (dservice.Tool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tools[name]
	return t, ok
}

// Tools lists the offered tools.
func (r *Registry) Tools() []dservice.Tool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]dservice.Tool, 0, len(r.tools))
	for _, t := range r.tools {
		out = append(out, t)
	}
	return out
}

// Status reports each server, by name.
func (r *Registry) Status() []ExternalStatus {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ExternalStatus, 0, len(r.servers))
	for _, e := range r.servers {
		e.mu.Lock()
		st := ExternalStatus{Name: e.cfg.Name, Tools: e.tools, Error: e.err, ErrorKind: e.kind, Starting: !e.ready && e.err == ""}
		if e.client != nil && e.ready {
			select {
			case <-e.client.Done():
			default:
				st.Connected = true
			}
		}
		e.mu.Unlock()
		out = append(out, st)
	}
	slices.SortFunc(out, func(a, b ExternalStatus) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// Close drops every connection.
func (r *Registry) Close() {
	r.mu.Lock()
	old := r.servers
	r.servers, r.tools = map[string]*external{}, map[string]dservice.Tool{}
	r.mu.Unlock()
	for _, e := range old {
		e.close()
	}
}

// Release drops the per-conversation children of threadEnv servers for one
// room — a deleted conversation's processes do not outlive it. The room's
// worker serializes the delete against its calls, so no tombstone is kept:
// a call that arrives after this simply spawns the room's child again.
func (r *Registry) Release(conversationID string) {
	r.mu.RLock()
	var closed []*external
	for _, e := range r.servers {
		e.mu.Lock()
		if child := e.rooms[conversationID]; child != nil {
			delete(e.rooms, conversationID)
			closed = append(closed, child)
		}
		e.mu.Unlock()
	}
	r.mu.RUnlock()
	for _, child := range closed {
		child.close()
	}
}

func (e *external) connect(ctx context.Context, r *Registry) error {
	e.dial.Lock()
	defer e.dial.Unlock()
	if e.ctx.Err() != nil {
		return errServerRemoved
	}
	if e.up() {
		return nil
	}
	// A dead-looking connection can still hold a live process — the client
	// reports done when its stream breaks, not when the child exits. Detach
	// and close it before the replacement dials, or the process leaks.
	e.mu.Lock()
	dead := e.client
	e.client = nil
	e.mu.Unlock()
	if dead != nil {
		_ = dead.Close()
	}
	ctx, cancel := context.WithTimeout(ctx, connectWait)
	defer cancel()
	defer context.AfterFunc(e.ctx, cancel)()
	var conn interface {
		Read([]byte) (int, error)
		Write([]byte) (int, error)
		Close() error
	}
	var client *mcp.Client
	var err error
	switch e.cfg.Transport {
	case enum.MCPHTTP, enum.MCPSSE:
		conn, err = mcp.Dial(e.cfg.URL, e.cfg.Headers, e.cfg.Transport == enum.MCPSSE)
	default:
		// The shared discovery connection of a threadEnv server gets the
		// variable present but empty; calls never run on it — they run on
		// the per-room child, whose environment already names its room.
		env := dservice.MCPEnvForThread(e.cfg.Env, e.cfg.ThreadEnv, "")
		if !e.cfg.Builtin {
			// The page watcher attributes the server's own ports to it:
			// stamped after the merge so no configured value overrides it.
			env = maps.Clone(env)
			if env == nil {
				env = map[string]string{}
			}
			env[dservice.AgentPageWorkEnv] = dservice.AgentPageMarkerMCP + e.cfg.Name
		}
		conn, err = mcp.Spawn(e.cfg.Command, e.cfg.Args, env, e.cfg.Cwd)
	}
	if err == nil {
		client, err = mcp.Connect(ctx, conn, r.clientName, r.version)
	}
	e.mu.Lock()
	if e.ctx.Err() != nil {
		// Removed while it was connecting: nothing owns this connection.
		e.mu.Unlock()
		if err == nil {
			_ = client.Close()
		}
		return errServerRemoved
	}
	defer e.mu.Unlock()
	if err != nil {
		cause := err
		// A remote transport reports the dial or HTTP failure behind the
		// protocol error; that typed cause is what ErrorKind reads.
		if l, ok := conn.(interface{ LastError() error }); ok {
			if le := l.LastError(); le != nil {
				cause = le
			}
		}
		e.client, e.err, e.kind = nil, err.Error(), mcp.ErrorKind(cause)
		r.log.Warn("MCP server unavailable", "server", e.cfg.Name, "error", err)
		return err
	}
	e.client, e.err, e.kind = client, "", ""
	return nil
}

// up reports whether the connection is open.
func (e *external) up() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.client == nil {
		return false
	}
	select {
	case <-e.client.Done():
		return false
	default:
		return true
	}
}

// room returns the per-conversation child of a threadEnv server, creating
// it on first use. The child's context ends with the parent's, so a server
// leaving the set takes every room's process with it; a dropped child
// reconnects under the same key with the same environment.
func (e *external) room(conversationID string) (*external, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ctx.Err() != nil {
		return nil, errServerRemoved
	}
	if e.rooms == nil {
		e.rooms = map[string]*external{}
	}
	child := e.rooms[conversationID]
	if child == nil {
		cfg := e.cfg
		cfg.Env = dservice.MCPEnvForThread(cfg.Env, cfg.ThreadEnv, conversationID)
		cfg.ThreadEnv = ""
		child = &external{cfg: cfg}
		child.ctx, child.stop = context.WithCancel(e.ctx)
		e.rooms[conversationID] = child
	}
	return child, nil
}

// close ends the connection, or the attempt to make one, and every
// per-room child with it.
func (e *external) close() {
	e.stop()
	e.mu.Lock()
	client := e.client
	e.client = nil
	rooms := e.rooms
	e.rooms = nil
	e.mu.Unlock()
	for _, child := range rooms {
		child.stop()
	}
	if client != nil {
		_ = client.Close()
	}
	for _, child := range rooms {
		child.close()
	}
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// toolName is the name the model sees: the sanitized server name, then
// the tool's, within the 64 characters providers allow. A result that
// starts with a digit gains an "mcp" prefix — providers like Gemini
// reject names that cannot start an identifier.
func toolName(server, tool string) string {
	name := unsafeName.ReplaceAllString(server, "_") + "_" + unsafeName.ReplaceAllString(tool, "_")
	if name[0] >= '0' && name[0] <= '9' {
		name = "mcp" + name
	}
	if len(name) > 64 {
		name = name[:64]
	}
	return name
}

type externalTool struct {
	reg    *Registry
	server string
	name   string
	schema valueobject.ToolSchema
}

func (t *externalTool) Schema() valueobject.ToolSchema { return t.schema }

func (t *externalTool) Execute(ctx context.Context, call entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	t.reg.mu.RLock()
	e := t.reg.servers[t.server]
	t.reg.mu.RUnlock()
	if e == nil {
		return dservice.ToolResult{}, fmt.Errorf("the MCP server %s was removed", t.server)
	}
	if e.cfg.ThreadEnv != "" {
		// A threadEnv server scopes itself per room: the call runs on the
		// child whose environment carries this conversation's id, never on
		// the shared discovery connection.
		id := dservice.ConversationID(ctx)
		if id == "" {
			return dservice.ToolResult{}, errors.New("this MCP server requires a conversation")
		}
		child, err := e.room(id)
		if err != nil {
			return dservice.ToolResult{}, fmt.Errorf("the MCP server %s is unavailable: %w", t.server, err)
		}
		e = child
	}
	if err := e.connect(ctx, t.reg); err != nil {
		return dservice.ToolResult{}, fmt.Errorf("the MCP server %s is unavailable: %w", t.server, err)
	}
	e.mu.Lock()
	client := e.client
	e.mu.Unlock()
	if client == nil {
		return dservice.ToolResult{}, errors.New("the MCP server " + t.server + " is not connected")
	}
	args := strings.TrimSpace(call.Input())
	if args == "" {
		args = "{}"
	}
	res, err := client.Call(ctx, t.name, []byte(args))
	if err != nil {
		return dservice.ToolResult{}, err
	}
	// The page watch learns which server printed what: a loopback URL in
	// this result may open a port this server's own marker holds, even
	// one that was already listening — its web UI from startup.
	if w := dservice.AgentPageWatchFrom(ctx); w != nil {
		w.ReportMCP(t.server, res.Text())
	}
	return toolResult(ctx, t.reg.outputs, dservice.ConversationID(ctx), call.ID(), res)
}
