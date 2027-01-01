package websocket

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	dtransport "github.com/jahrulnr/nusashell/infrastructure/delivery/transport"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// TerminalService attaches the caller to an owner terminal of a place —
// a live session's id reattaches it, an empty one starts a new session.
// *appconversation.ConversationApp satisfies it.
type TerminalService interface {
	OpenTerminal(ctx context.Context, p appconversation.Place, dir string, cols, rows int, sessionID string) (*appconversation.TerminalView, error)
}

// SignInService runs an agent's interactive sign-in on a terminal.
// *appagent.AgentApp satisfies it.
type SignInService interface {
	SignIn(ctx context.Context, id, methodID string, cols, rows int) (dservice.Shell, error)
}

// TerminalHandler serves the owner's terminals — a thread's detachable
// shell sessions and an agent's one-shot sign-in: output as binary
// messages; input, resizes and the exit as JSON.
type TerminalHandler struct {
	svc      TerminalService
	agents   SignInService
	origin   *Handler
	upgrader websocket.Upgrader
}

func NewTerminalHandler(svc TerminalService, agents SignInService, authorities []string) *TerminalHandler {
	h := &TerminalHandler{svc: svc, agents: agents, origin: &Handler{authorities: append([]string(nil), authorities...)}}
	h.upgrader = websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return h.origin.originAllowed(r.Header.Get("Origin")) }}
	return h
}

// terminalMessage is both directions' JSON: the viewer sends input and
// resize; the server sends ready (with the folder, the session id and
// its state) and exit.
type terminalMessage struct {
	Type    string `json:"type"`
	Data    string `json:"data,omitempty"`
	Cols    int    `json:"cols,omitempty"`
	Rows    int    `json:"rows,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
	Session string `json:"session,omitempty"`
	State   string `json:"state,omitempty"`
	OK      bool   `json:"ok,omitempty"`
	Message string `json:"message,omitempty"`
}

func (h *TerminalHandler) problem(c *gin.Context, status int, code, detail string) {
	c.Header("Content-Type", "application/problem+json")
	c.AbortWithStatusJSON(status, dtransport.NewProblem(status, code, detail))
}

// fail answers a refused open with the problem body the contract classes
// the error into — a blocked host is 503 workload_unavailable — and any
// display-safe extra fields the error carries beside detail: the blocked
// diagnosis rides there, the same object the terminal list carries.
func (h *TerminalHandler) fail(c *gin.Context, err error) {
	status, code, detail := dtransport.ClassifyError(err)
	body := dtransport.NewProblem(status, code, detail)
	payload := gin.H{"type": body.Type, "title": body.Title, "status": body.Status, "code": body.Code}
	if detail != "" {
		payload["detail"] = detail
	}
	for key, value := range apperror.ExtraFields(err) {
		switch key {
		case "type", "title", "status", "code", "detail":
		default:
			payload[key] = value
		}
	}
	c.Header("Content-Type", "application/problem+json")
	c.AbortWithStatusJSON(status, payload)
}

// Serve is the gin handler for GET /api/conversations/:id/terminal and
// GET /api/terminal (a draft's projectId or workspace). ?session=<id>
// reattaches a live session — its scrollback replays, then output
// streams; without it a new session starts.
func (h *TerminalHandler) Serve(c *gin.Context) {
	if !h.origin.originAllowed(c.Request.Header.Get("Origin")) {
		h.problem(c, http.StatusForbidden, "forbidden_origin", "websocket upgrade requires an exact Origin")
		return
	}
	p := appconversation.Place{
		ConversationID: c.Param("id"),
		ProjectID:      strings.TrimSpace(c.Query("projectId")),
		Workspace:      strings.TrimSpace(c.Query("workspace")),
		Environment:    enum.Environment(strings.TrimSpace(c.Query("environment"))),
		TargetID:       strings.TrimSpace(c.Query("environmentTargetId")),
	}
	for _, id := range []string{p.ConversationID, p.ProjectID, p.TargetID} {
		if id != "" && valueobject.ValidID(id) != nil {
			h.problem(c, http.StatusBadRequest, "invalid_argument", "invalid id")
			return
		}
	}
	cols, _ := strconv.Atoi(c.Query("cols"))
	rows, _ := strconv.Atoi(c.Query("rows"))
	ctx, cancel := context.WithCancel(context.WithoutCancel(c.Request.Context()))
	defer cancel()
	view, err := h.svc.OpenTerminal(ctx, p, c.Query("cwd"), clampSize(cols, 80), clampSize(rows, 24), strings.TrimSpace(c.Query("session")))
	if err != nil {
		if strings.HasPrefix(apperror.As(err).Code(), "docker_") {
			h.refuse(c, err)
			return
		}
		h.fail(c, err)
		return
	}
	h.pumpView(ctx, cancel, c, view)
}

// ServeSignIn is the gin handler for GET /api/agents/:id/sign-in: the
// agent's terminal sign-in method methodId, run until it exits.
func (h *TerminalHandler) ServeSignIn(c *gin.Context) {
	if !h.origin.originAllowed(c.Request.Header.Get("Origin")) {
		h.problem(c, http.StatusForbidden, "forbidden_origin", "websocket upgrade requires an exact Origin")
		return
	}
	cols, _ := strconv.Atoi(c.Query("cols"))
	rows, _ := strconv.Atoi(c.Query("rows"))
	ctx, cancel := context.WithCancel(context.WithoutCancel(c.Request.Context()))
	defer cancel()
	sh, err := h.agents.SignIn(ctx, c.Param("id"), c.Query("methodId"), clampSize(cols, 80), clampSize(rows, 24))
	if err != nil {
		h.fail(c, err)
		return
	}
	h.pump(ctx, cancel, c, sh, terminalMessage{Type: "ready"}, "The sign-in")
}

// refuse tells the page why a container could not open a terminal: a
// browser cannot read the body of a refused WebSocket, and this reason is
// one the owner acts on.
func (h *TerminalHandler) refuse(c *gin.Context, err error) {
	ws, upErr := h.upgrader.Upgrade(c.Writer, c.Request, nil)
	if upErr != nil {
		return
	}
	defer ws.Close()
	_ = ws.SetWriteDeadline(time.Now().Add(15 * time.Second))
	_ = ws.WriteJSON(terminalMessage{Type: "exit", Message: err.Error()})
	_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
}

// pumpView upgrades the request and joins the socket to the session's
// view: the scrollback replays first, then live output streams until the
// shell exits or the viewer detaches. The session itself carries on.
func (h *TerminalHandler) pumpView(ctx context.Context, cancel context.CancelFunc, c *gin.Context, view *appconversation.TerminalView) {
	defer view.Detach()
	ws, err := h.upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	ws.SetReadLimit(1 << 20)

	var wmu sync.Mutex
	write := func(kind int, b []byte) bool {
		wmu.Lock()
		defer wmu.Unlock()
		_ = ws.SetWriteDeadline(time.Now().Add(15 * time.Second))
		return ws.WriteMessage(kind, b) == nil
	}
	send := func(m terminalMessage) bool {
		b, _ := json.Marshal(m)
		return write(websocket.TextMessage, b)
	}
	if !send(terminalMessage{Type: "ready", Cwd: view.Cwd, Session: view.ID, State: view.State}) {
		return
	}
	for _, chunk := range view.Replay {
		if !write(websocket.BinaryMessage, chunk) {
			return
		}
	}

	// Live output streams until the viewer is detached or the session
	// ends; the exit channel always answers once Live closes.
	go func() {
		defer cancel()
		for chunk := range view.Live {
			if !write(websocket.BinaryMessage, chunk) {
				return
			}
		}
		werr := <-view.Exit
		if errors.Is(werr, appconversation.ErrViewerDropped) {
			return
		}
		m := terminalMessage{Type: "exit", OK: werr == nil, Message: "The shell exited."}
		if werr != nil {
			m.Message = "The shell ended: " + werr.Error()
		}
		send(m)
		wmu.Lock()
		_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
		wmu.Unlock()
	}()
	go func() {
		ping := time.NewTicker(25 * time.Second)
		defer ping.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ping.C:
				wmu.Lock()
				err := ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(10*time.Second))
				wmu.Unlock()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()
	go func() {
		<-ctx.Done()
		_ = ws.Close() // unblocks the read below
	}()
	for {
		kind, data, err := ws.ReadMessage()
		if err != nil {
			return
		}
		if kind == websocket.BinaryMessage {
			if view.State == "live" {
				if err := view.Input(data); err != nil {
					return
				}
			}
			continue
		}
		var m terminalMessage
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		switch m.Type {
		case "input":
			if view.State == "live" {
				if err := view.Input([]byte(m.Data)); err != nil {
					return
				}
			}
		case "resize":
			view.Resize(clampSize(m.Cols, 80), clampSize(m.Rows, 24))
		}
	}
}

// pump upgrades the request and joins the socket to sh until either side
// ends; what names the program in its exit message.
func (h *TerminalHandler) pump(ctx context.Context, cancel context.CancelFunc, c *gin.Context, sh dservice.Shell, ready terminalMessage, what string) {
	defer sh.Close()
	ws, err := h.upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	ws.SetReadLimit(1 << 20)

	var wmu sync.Mutex
	write := func(kind int, b []byte) bool {
		wmu.Lock()
		defer wmu.Unlock()
		_ = ws.SetWriteDeadline(time.Now().Add(15 * time.Second))
		return ws.WriteMessage(kind, b) == nil
	}
	send := func(m terminalMessage) bool {
		b, _ := json.Marshal(m)
		return write(websocket.TextMessage, b)
	}
	if !send(ready) {
		return
	}

	// Output streams until the shell closes its side; then its exit is
	// reported and the socket ends.
	go func() {
		defer cancel()
		buf := make([]byte, 32<<10)
		for {
			n, err := sh.Read(buf)
			if n > 0 && !write(websocket.BinaryMessage, buf[:n]) {
				return
			}
			if err != nil {
				break
			}
		}
		werr := sh.Wait()
		m := terminalMessage{Type: "exit", OK: werr == nil, Message: what + " exited."}
		if werr != nil {
			m.Message = what + " ended: " + werr.Error()
		}
		send(m)
		wmu.Lock()
		_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
		wmu.Unlock()
	}()
	go func() {
		ping := time.NewTicker(25 * time.Second)
		defer ping.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ping.C:
				wmu.Lock()
				err := ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(10*time.Second))
				wmu.Unlock()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()
	go func() {
		<-ctx.Done()
		_ = ws.Close() // unblocks the read below
	}()
	for {
		kind, data, err := ws.ReadMessage()
		if err != nil {
			return
		}
		if kind == websocket.BinaryMessage {
			if _, err := sh.Write(data); err != nil {
				return
			}
			continue
		}
		var m terminalMessage
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		switch m.Type {
		case "input":
			if _, err := sh.Write([]byte(m.Data)); err != nil {
				return
			}
		case "resize":
			_ = sh.Resize(clampSize(m.Cols, 80), clampSize(m.Rows, 24))
		}
	}
}

func clampSize(n, def int) int {
	switch {
	case n <= 0:
		return def
	case n > 1000:
		return 1000
	}
	return n
}
