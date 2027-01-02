package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/service/agent/acp"
)

// maxListedSessions bounds one session list, so an agent with years of
// history, or one that never ends its pages, still answers.
const maxListedSessions = 2000

// Sessions lists the sessions the agent keeps on this computer, its own and
// those other clients opened, newest first. It asks a process of its own and
// ends it, so no thread's process is started, kept, or disturbed.
func (r *Runtime) Sessions(ctx context.Context, a *aggregate.Agent) (dservice.AgentSessionList, error) {
	client, end, err := r.openHistory(ctx, a, &historyHandler{})
	if err != nil {
		return dservice.AgentSessionList{}, err
	}
	defer end()
	return listSessions(ctx, client)
}

// SessionHistory reads one session whole, without continuing it: the
// agent replays what it kept, and the replay becomes messages the way a live
// turn's stream does. Nothing is prompted, and the session stays as it was.
// The messages carry no times of their own, because ACP does not send them.
func (r *Runtime) SessionHistory(ctx context.Context, a *aggregate.Agent, sessionID, folder string) (dservice.AgentSession, []entity.Message, error) {
	h := &historyHandler{ctx: ctx, sessionID: sessionID}
	if r.opts.Uploads != nil {
		h.save = func(ctx context.Context, name, mediaType string, data []byte) (valueobject.Attachment, error) {
			_, kept, err := r.opts.Uploads.Save(ctx, name, mediaType, data)
			return kept, err
		}
	}
	client, end, err := r.openHistory(ctx, a, h)
	if err != nil {
		return dservice.AgentSession{}, nil, err
	}
	defer end()
	found := dservice.AgentSession{ID: sessionID, Folder: folder}
	if caps := client.Capabilities(); !caps.SupportsLoad() && !caps.SupportsSessionRead() {
		return dservice.AgentSession{}, nil, dservice.ErrAgentHistoryUnsupported
	}
	if folder == "" {
		list, err := listSessions(ctx, client)
		if err != nil {
			return dservice.AgentSession{}, nil, err
		}
		i := slices.IndexFunc(list.Sessions, func(s dservice.AgentSession) bool { return s.ID == sessionID })
		if i < 0 {
			return dservice.AgentSession{}, nil, apperror.New(404, "the agent no longer lists this session", nil)
		}
		found = list.Sessions[i]
	}
	h.mu.Lock()
	h.session = found
	h.mu.Unlock()

	if client.Capabilities().SupportsSessionRead() {
		// The extension reads the record alone: no session opens, so the
		// agent starts no model, hook, or MCP server for it.
		err = client.ReadSession(ctx, sessionID, found.Folder)
	} else {
		r.ensureWorkspaceTrust(ctx, a, found.Folder)
		_, err = client.LoadSession(ctx, acp.LoadSessionRequest{SessionID: sessionID, Cwd: found.Folder})
		if err == nil {
			// The replay may go on after the response, see replayQuiet.
			err = h.settle(ctx)
			closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_ = client.CloseSession(closeCtx, sessionID)
			cancel()
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return dservice.AgentSession{}, nil, ctx.Err()
		}
		if acp.IsAuthRequired(err) {
			return dservice.AgentSession{}, nil, errAuthRequired(err)
		}
		return dservice.AgentSession{}, nil, apperror.New(502, "the agent could not read this session", err)
	}
	messages, err := h.finish()
	return found, messages, err
}

// openHistory starts the agent in a process that only reads history: it
// offers no files, terminal, or questions, and no prompt is ever sent.
func (r *Runtime) openHistory(ctx context.Context, a *aggregate.Agent, h *historyHandler) (*acp.Client, func(), error) {
	client, end, err := r.startApart(ctx, a, "history", &acp.ClientCapabilities{}, h)
	if err != nil {
		if acp.IsAuthRequired(err) {
			return nil, nil, errAuthRequired(err)
		}
		if admitPassErr(err) {
			return nil, nil, err
		}
		r.log.Warn("the agent could not start to read its history", "agent", a.ID(), "error", err)
		return nil, nil, apperror.New(502, "agent failed to start", err)
	}
	return client, end, nil
}

func listSessions(ctx context.Context, client *acp.Client) (dservice.AgentSessionList, error) {
	caps := client.Capabilities()
	if !caps.SupportsList() || (!caps.SupportsLoad() && !caps.SupportsSessionRead()) {
		return dservice.AgentSessionList{}, nil
	}
	out := dservice.AgentSessionList{Supported: true}
	seen := map[string]bool{}
	for cursor := ""; ; {
		page, err := client.ListSessions(ctx, cursor)
		if err != nil {
			if ctx.Err() != nil {
				return dservice.AgentSessionList{}, ctx.Err()
			}
			if acp.IsAuthRequired(err) {
				return dservice.AgentSessionList{}, errAuthRequired(err)
			}
			return dservice.AgentSessionList{}, apperror.New(502, "the agent could not list its sessions", err)
		}
		added := false
		for _, s := range page.Sessions {
			if s.SessionID == "" || seen[s.SessionID] {
				continue
			}
			seen[s.SessionID], added = true, true
			at, _ := time.Parse(time.RFC3339, s.UpdatedAt)
			out.Sessions = append(out.Sessions, dservice.AgentSession{ID: s.SessionID, Title: strings.TrimSpace(s.Title), Folder: s.Cwd, UpdatedAt: at})
		}
		if page.NextCursor == "" || !added {
			break
		}
		if len(out.Sessions) >= maxListedSessions {
			out.More = true
			break
		}
		cursor = page.NextCursor
	}
	slices.SortStableFunc(out.Sessions, func(a, b dservice.AgentSession) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	return out, nil
}

// historyHandler turns one session's replay into messages as it arrives.
type historyHandler struct {
	ctx       context.Context
	sessionID string // the one to read; "" for a handler that only lists
	save      func(ctx context.Context, name, mediaType string, data []byte) (valueobject.Attachment, error)

	mu       sync.Mutex
	session  dservice.AgentSession // as listed, once known
	heard    time.Time             // the last update of this session
	messages []entity.Message
	err      error
	// open collects the message being replayed: a user's or an agent's turn,
	// which runs until the other side speaks. userID is the open user
	// message's ACP id, which tells two in a row apart.
	open   *turnSink
	user   bool
	userID string
}

func (h *historyHandler) OnNotification(method, sessionID string, raw json.RawMessage, _ uint64) {
	if method != "session/update" || sessionID != h.sessionID || sessionID == "" {
		return
	}
	var u acp.SessionUpdate
	if json.Unmarshal(raw, &u) != nil {
		return
	}
	user := u.SessionUpdate == "user_message_chunk"
	if !user && !agentUpdateKind(u.SessionUpdate) {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.heard = time.Now()
	if h.open == nil || h.user != user || (user && u.MessageID != h.userID) {
		h.closeLocked()
		h.open = newTurnSink(h.ctx, nil, nil)
		h.open.save = h.save
		if h.session.Folder != "" {
			h.open.folders = []string{h.session.Folder}
		}
		h.user, h.userID = user, u.MessageID
	}
	if !user {
		h.open.update(u)
		return
	}
	// The owner's words arrive in the shape of an agent's, so the same sink
	// puts their text and files together. A file that cannot be shown keeps
	// its name in the text.
	u.SessionUpdate = "agent_message_chunk"
	files := h.open.media
	h.open.update(u)
	var block acp.ContentBlock
	if json.Unmarshal(u.Content, &block) == nil && block.Type != "" && block.Type != "text" && h.open.media == files {
		name := block.Name
		if name == "" {
			name = block.URI
		}
		if name == "" && block.Resource != nil {
			name = block.Resource.URI
		}
		if name == "" {
			name = block.Type
		}
		text, _ := json.Marshal(acp.ContentBlock{Type: "text", Text: "\n[" + name + "]\n"})
		h.open.update(acp.SessionUpdate{SessionUpdate: "agent_message_chunk", MessageID: u.MessageID, Content: text})
	}
}

// closeLocked ends the open message and keeps it. Callers hold h.mu.
func (h *historyHandler) closeLocked() {
	t := h.open
	h.open = nil
	if t == nil {
		return
	}
	if at := h.session.UpdatedAt; !at.IsZero() {
		for _, c := range t.calls {
			c.at = at
		}
	}
	msg, err := t.finish(acp.PromptResult{StopReason: "end_turn"}, nil, false)
	if err != nil {
		h.err = errors.Join(h.err, err)
		return
	}
	if h.user {
		files := msg.Media()
		said, err := entity.NewMessage(enum.RoleUser, strings.TrimSpace(msg.Content()))
		if err != nil {
			h.err = errors.Join(h.err, err)
			return
		}
		said.SetAttachments(files)
		if said.Content() != "" || len(files) > 0 {
			h.messages = append(h.messages, said)
		}
		return
	}
	for _, c := range msg.ToolCalls() {
		out := c.Output()
		if c.Failed() && out == "" {
			out = dservice.MissingToolResult
		}
		// The time the call took is not known, and the time since is not it.
		_ = msg.SetStoredToolOutput(c.ID(), out, "")
	}
	if len(msg.Parts()) > 0 || len(msg.ToolCalls()) > 0 {
		h.messages = append(h.messages, *msg)
	}
}

// settle waits until the replay has been quiet for replayQuiet.
func (h *historyHandler) settle(ctx context.Context) error {
	start := time.Now()
	for {
		h.mu.Lock()
		last := h.heard
		h.mu.Unlock()
		if last.Before(start) {
			last = start
		}
		wait := time.Until(last.Add(replayQuiet))
		if wait <= 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

func (h *historyHandler) finish() ([]entity.Message, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closeLocked()
	return h.messages, h.err
}

// OnRequest refuses everything: reading history needs nothing from here, and
// nobody is there to answer.
func (h *historyHandler) OnRequest(_ context.Context, method string, _ json.RawMessage) (any, *acp.RPCError) {
	if method == "session/request_permission" {
		return cancelledPermission(), nil
	}
	return nil, &acp.RPCError{Code: acp.CodeMethodNotFound, Message: "method not found: " + method}
}

func (h *historyHandler) OnStderr(string) {}
func (h *historyHandler) OnExit(error)    {}

// startApart starts the agent in a process no thread uses, under the same
// rules as a room's process through admitLaunch: it waits out an Exclusive
// hold on the executable's real path — or, when the command cannot be
// resolved, on any hold — and counts as launching until end has closed it, so
// Exclusive never swaps the binary under it. purpose names it in the log.
func (r *Runtime) startApart(ctx context.Context, a *aggregate.Agent, purpose string, caps *acp.ClientCapabilities, h acp.Handler) (client *acp.Client, end func(), err error) {
	command, key, err := r.admitLaunch(ctx, a)
	if err != nil {
		return nil, nil, err
	}
	release := func() {
		r.mu.Lock()
		r.launching[key]--
		r.mu.Unlock()
	}
	client, err = acp.Start(ctx, acp.ClientConfig{
		Command:      command,
		Args:         a.Args(),
		Env:          r.launchEnv(a),
		Log:          r.log.With("agent", a.ID(), "purpose", purpose),
		Workloads:    r.opts.Workloads,
		ClientInfo:   acp.Implementation{Name: r.opts.ClientName, Title: r.opts.ClientTitle, Version: r.opts.ClientVersion},
		Capabilities: caps,
	}, h)
	if err != nil {
		release()
		return nil, nil, err
	}
	return client, func() {
		_ = client.Close()
		release()
	}, nil
}
