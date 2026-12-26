// Package transcript writes a thread as JSONL, one message per line: the
// shape the conversation export and the file a fresh agent session is
// pointed at share. It is a projection, not the store's format — one whole
// history, tool outputs folded into their calls, no replay artifacts.
package transcript

import (
	"encoding/json"
	"io"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Fields describes one line, for whoever is told to read the file.
const Fields = `{"threadId","title","seq","role","by":{"agent","provider","model"},"userType","from","text","relay","event","handoff","dispatch","chat","steers":[],"tools":[{"name","input","output","failed"}],"at"}`

// Author is who wrote a reply.
type Author struct {
	Agent    string `json:"agent,omitempty"`
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
}

// AuthorOf projects a message's author; nil when none was recorded.
func AuthorOf(m entity.Message) *Author {
	a := m.Author()
	if a.IsZero() {
		return nil
	}
	return &Author{Agent: a.AgentID, Provider: a.ProviderID, Model: a.ModelID}
}

// Tool is one tool call. Output is present only when it was asked for.
type Tool struct {
	Name string `json:"name"`
	// Description is what the call does, projected by the domain — one line,
	// never the input or the output.
	Description string `json:"description,omitempty"`
	Input       string `json:"input"`
	Output      string `json:"output,omitempty"`
	Failed      bool   `json:"failed,omitempty"`
}

type line struct {
	Thread   string                   `json:"threadId"`
	Title    string                   `json:"title"`
	Seq      int                      `json:"seq"`
	Role     string                   `json:"role"`
	By       *Author                  `json:"by,omitempty"`
	UserType string                   `json:"userType,omitempty"`
	From     string                   `json:"from,omitempty"`
	Text     string                   `json:"text,omitempty"`
	Relay    *valueobject.Relay       `json:"relay,omitempty"`
	Event    *valueobject.SystemEvent `json:"event,omitempty"`
	Handoff  *valueobject.Handoff     `json:"handoff,omitempty"`
	Dispatch *valueobject.Dispatch    `json:"dispatch,omitempty"`
	Chat     *valueobject.ChatSource  `json:"chat,omitempty"`
	// Steers is input the owner sent into a running turn; it lives inside
	// the reply it steered, not on a line of its own.
	Steers []string `json:"steers,omitempty"`
	Tools  []Tool   `json:"tools,omitempty"`
	At     string   `json:"at"`
}

// Write encodes a thread's user and assistant messages and answers how
// many lines it wrote. history is the thread from its first message, so a
// message's index is its seq.
func Write(w io.Writer, threadID, title string, history []entity.Message, includeToolOutput bool) (int, error) {
	enc := json.NewEncoder(w)
	count := 0
	for seq, m := range history {
		if m.Role() != enum.RoleUser && m.Role() != enum.RoleAssistant {
			continue
		}
		l := line{Thread: threadID, Title: title, Seq: seq, Role: string(m.Role()), By: AuthorOf(m),
			UserType: m.UserType().String(), Text: m.Content(), At: m.CreatedAt().UTC().Format(time.RFC3339)}
		if m.Role() == enum.RoleUser {
			l.From = m.From()
			if r := m.Relay(); r.ID != "" {
				l.Relay = &r
			}
			if e := m.Event(); e.Set() {
				l.Event = &e
			}
			if h := m.Handoff(); h.Set() {
				l.Handoff = &h
			}
			if d := m.Dispatch(); d.Set() {
				l.Dispatch = &d
			}
			if c := m.Chat(); c.Set() {
				l.Chat = &c
			}
		}
		for _, p := range m.Parts() {
			if p.Kind == entity.MessagePartSteer {
				l.Steers = append(l.Steers, p.Text)
			}
		}
		for _, c := range m.ToolCalls() {
			t := Tool{Name: c.Name(), Description: c.Activity(), Input: c.Input(), Failed: c.Failed()}
			if includeToolOutput {
				t.Output = c.Output()
			}
			l.Tools = append(l.Tools, t)
		}
		if err := enc.Encode(l); err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}
