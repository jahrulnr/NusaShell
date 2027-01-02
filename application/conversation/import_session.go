package appconversation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

const (
	// sessionListTimeout covers an agent's start and its list of sessions,
	// sessionReadTimeout one session's whole history besides.
	sessionListTimeout = 2 * time.Minute
	sessionReadTimeout = 5 * time.Minute
)

// AgentSessionView is one session an agent keeps, as the import offers it.
type AgentSessionView struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Folder string `json:"folder"`
	// UpdatedAt is the session's last activity; nil when the agent does not
	// say.
	UpdatedAt *time.Time `json:"updatedAt"`
	// ConversationID is the thread an earlier import made of it.
	ConversationID string `json:"conversationId,omitempty"`
}

// AgentSessionsView is the import's offer for one agent. Supported is false
// for an agent that cannot hand its sessions over. Own counts the sessions
// left out because a thread here works in them.
type AgentSessionsView struct {
	Supported bool               `json:"supported"`
	More      bool               `json:"more"`
	Own       int                `json:"own"`
	Sessions  []AgentSessionView `json:"sessions"`
}

// SessionImport is the thread one import made.
type SessionImport struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	MessageCount int    `json:"messageCount"`
}

// AgentSessions lists what an agent keeps from work done outside this
// install: in a terminal, an editor, or another client.
func (app *ConversationApp) AgentSessions(ctx context.Context, agentID string) (AgentSessionsView, error) {
	deps := app.depsSnapshot()
	if deps.Agents == nil || deps.AgentRuntime == nil {
		return AgentSessionsView{}, apperror.New(503, "agent runtime unavailable", nil)
	}
	agent, err := deps.Agents.Load(ctx, agentID)
	if err != nil {
		return AgentSessionsView{}, err
	}
	infos, err := deps.Convs.List(ctx)
	if err != nil {
		return AgentSessionsView{}, err
	}
	own, rooms := map[string]bool{}, map[string]bool{}
	for _, info := range infos {
		rooms[info.ID] = true
		own[info.AgentSession] = true
		for _, parked := range info.ParkedSessions {
			own[parked.ID] = true
		}
	}
	ctx, cancel := context.WithTimeout(ctx, sessionListTimeout)
	defer cancel()
	list, err := deps.AgentRuntime.Sessions(ctx, agent)
	if err != nil {
		return AgentSessionsView{}, err
	}
	view := AgentSessionsView{Supported: list.Supported, More: list.More, Sessions: []AgentSessionView{}}
	for _, s := range list.Sessions {
		if own[s.ID] {
			view.Own++
			continue
		}
		row := AgentSessionView{ID: s.ID, Title: clip(s.Title, titleMaxRunes), Folder: s.Folder}
		if !s.UpdatedAt.IsZero() {
			row.UpdatedAt = &s.UpdatedAt
		}
		if id := sessionRoomID(agentID, s.ID); rooms[id] {
			row.ConversationID = id
		}
		view.Sessions = append(view.Sessions, row)
	}
	return view, nil
}

// ImportAgentSession copies one of those sessions into a new thread on the
// same agent. The thread holds the record alone and no handle of the session:
// its first prompt opens a session of its own, which gets the record as a
// recap and a history folder, so neither going on here nor deleting the
// thread can touch the original. A session is imported once, under an id made
// of the agent's and its own.
func (app *ConversationApp) ImportAgentSession(ctx context.Context, agentID, sessionID string) (SessionImport, error) {
	deps := app.depsSnapshot()
	importer, ok := deps.Convs.(drepo.ConversationImporter)
	if !ok || deps.Agents == nil || deps.AgentRuntime == nil {
		return SessionImport{}, apperror.New(503, "conversation store cannot publish imports", nil)
	}
	agent, err := deps.Agents.Load(ctx, agentID)
	if err != nil {
		return SessionImport{}, err
	}
	id := sessionRoomID(agentID, sessionID)
	release, err := app.reserveImportRooms(id)
	if err != nil {
		return SessionImport{}, err
	}
	defer release()
	infos, err := deps.Convs.List(ctx)
	if err != nil {
		return SessionImport{}, err
	}
	if slices.ContainsFunc(infos, func(info drepo.ConversationInfo) bool { return info.ID == id }) {
		return SessionImport{}, apperror.NewCoded(409, "agent_session_imported", "this session is already a thread here; delete that thread to import it again", nil)
	}
	ctx, cancel := context.WithTimeout(ctx, sessionReadTimeout)
	defer cancel()
	session, messages, err := deps.AgentRuntime.SessionHistory(ctx, agent, sessionID)
	if err != nil {
		return SessionImport{}, err
	}
	if len(messages) == 0 {
		return SessionImport{}, apperror.NewCoded(422, "agent_session_empty", "this session has no messages to import", nil)
	}

	at := session.UpdatedAt
	if at.IsZero() {
		at = time.Now()
	}
	note, err := sessionNote(agent, session, at)
	if err != nil {
		return SessionImport{}, err
	}
	messages = append([]entity.Message{note}, messages...)
	// The agent names no time per message. They all take the session's last
	// one, a millisecond apart so that they keep their order.
	first := at.Add(-time.Duration(len(messages)) * time.Millisecond)
	title := clip(strings.Join(strings.Fields(session.Title), " "), titleMaxRunes)
	for i := range messages {
		m := &messages[i]
		m.SetCreatedAt(first.Add(time.Duration(i+1) * time.Millisecond))
		if m.Role() == enum.RoleAssistant {
			m.SetAuthor(valueobject.Author{AgentID: agentID})
		} else if title == "" && i > 0 {
			title = clip(strings.Join(strings.Fields(m.Content()), " "), titleMaxRunes)
		}
	}
	room := drepo.ImportedRoom{
		ID: id, AgentID: agentID, Environment: enum.EnvironmentLocal.String(),
		CreatedAt: first, UpdatedAt: at, Messages: messages,
	}
	if room.ProjectID, room.Workspace, err = sessionPlace(ctx, deps.Projects, session.Folder); err != nil {
		return SessionImport{}, err
	}
	names := make([]valueobject.RoomName, 0, len(infos))
	used := map[string]bool{}
	for _, info := range infos {
		names = append(names, valueobject.RoomName{ID: info.ID, Label: info.Label, Title: info.Title})
		used[valueobject.NormalizeLabel(info.Label)] = true
	}
	intn := importNameIntn(id)
	room.Title = valueobject.ResolveRoomNames(names, []valueobject.RoomName{{ID: id, Title: title}}, intn)[0].Title
	room.Label = valueobject.PickLabel(used, intn)
	if err := importer.ImportLive(context.WithoutCancel(ctx), room, nil); err != nil {
		return SessionImport{}, err
	}
	release()
	app.notifyChanged(id)
	return SessionImport{ID: id, Title: room.Title, MessageCount: len(messages) - 1}, nil
}

// sessionRoomID is the id of the thread an import makes of a session, so a
// second import finds the first.
func sessionRoomID(agentID, sessionID string) string {
	sum := sha256.Sum256([]byte(agentID + "\x00" + sessionID))
	return "c_session_" + hex.EncodeToString(sum[:12])
}

// sessionPlace answers where an imported thread works: the project whose
// primary folder the session worked in, else the folder itself, else nowhere
// when that folder is gone.
func sessionPlace(ctx context.Context, projects drepo.Project, folder string) (projectID, workspace string, err error) {
	if !filepath.IsAbs(folder) {
		return "", "", nil
	}
	folder = filepath.Clean(folder)
	if info, err := os.Stat(folder); err != nil || !info.IsDir() {
		return "", "", nil
	}
	if projects != nil {
		all, err := projects.List(ctx)
		if err != nil {
			return "", "", err
		}
		for _, p := range all {
			if p.Primary() == folder {
				return p.ID(), "", nil
			}
		}
	}
	return "", folder, nil
}

// sessionNote opens an imported thread: where the record comes from, and what
// in it is not exact.
func sessionNote(agent *aggregate.Agent, session dservice.AgentSession, at time.Time) (entity.Message, error) {
	note, err := entity.NewMessage(enum.RoleUser, fmt.Sprintf(
		"The messages below were imported from a session %s kept outside NusaShell. They are a copy, and going on here leaves that session as it is.\n\n"+
			"- Folder: `%s`\n- Last active: %s. The agent gives no time for each message, so all of them show this one.\n- Session: `%s`",
		agent.Name(), session.Folder, at.Format("2 Jan 2006 15:04 MST"), session.ID))
	if err != nil {
		return entity.Message{}, err
	}
	note.SetUserType(enum.LLMUserTypeEvent)
	note.SetEvent(valueobject.NewSystemEvent("", "import", enum.EventRoutine, "Imported from "+agent.Name()))
	return note, nil
}
