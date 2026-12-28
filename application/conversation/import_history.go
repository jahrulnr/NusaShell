package appconversation

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// importHistoryMessage is one message as the import compares it: what an
// export document carries back into a room, and nothing else. A value the
// server derives when it answers a read (a rating, a tool's activity line,
// an attachment's modality) and one that never leaves the install (a content
// pin, a verified chat actor) take no part. A new response field changes
// nothing here; a field the import starts restoring is added here with it.
type importHistoryMessage struct {
	ID               string                        `json:"id"`
	Role             string                        `json:"role"`
	Content          string                        `json:"content"`
	CreatedAt        time.Time                     `json:"createdAt"`
	Finish           string                        `json:"finish"`
	InterruptCause   string                        `json:"interruptCause"`
	Heartbeat        valueobject.HeartbeatRef      `json:"heartbeat"`
	Parts            []importHistoryPart           `json:"parts"`
	ToolCalls        []importHistoryCall           `json:"toolCalls"`
	Attachments      []importHistoryFile           `json:"attachments"`
	SentFiles        []importHistoryFile           `json:"sentFiles"`
	Receipt          string                        `json:"receipt"`
	DeliveryFailures []valueobject.DeliveryFailure `json:"deliveryFailures"`
	References       []importHistoryReference      `json:"references"`
	Annotations      []valueobject.Annotation      `json:"annotations"`
	// User and Assistant hold what the export writes for that role alone.
	User      *importHistoryUser      `json:"user"`
	Assistant *importHistoryAssistant `json:"assistant"`
}

type importHistoryUser struct {
	UserType        string                             `json:"userType"`
	InputID         string                             `json:"inputId"`
	Steer           bool                               `json:"steer"`
	Relay           [3]string                          `json:"relay"` // id, label, title
	Event           valueobject.SystemEvent            `json:"event"`
	Handoff         valueobject.Handoff                `json:"handoff"`
	Dispatch        valueobject.Dispatch               `json:"dispatch"`
	Chat            importHistoryChat                  `json:"chat"`
	BindingFallback *valueobject.BindingFallbackNotice `json:"bindingFallback"`
	Guard           *valueobject.GuardFeedback         `json:"guard"`
}

type importHistoryAssistant struct {
	Author    valueobject.Author    `json:"author"`
	TurnStats valueobject.TurnStats `json:"turnStats"`
	NoReply   bool                  `json:"noReply"`
}

type importHistoryChat struct {
	Channel string `json:"channel"`
	Sender  string `json:"sender"`
	Owner   bool   `json:"owner"`
	Quote   string `json:"quote"`
	Lost    int    `json:"lost"`
}

type importHistoryFile struct {
	MediaType string `json:"mediaType"`
	URI       string `json:"uri"`
	Name      string `json:"name"`
}

type importHistoryPart struct {
	Kind       string `json:"kind"`
	Text       string `json:"text"`
	ToolCallID string `json:"toolCallId"`
	SteerInput string `json:"steerInput"`
	// Files are a steer part's uploads, or the one file of a media part.
	Files []importHistoryFile `json:"files"`
}

type importHistoryCall struct {
	ID       string              `json:"id"`
	Name     string              `json:"name"`
	Type     string              `json:"type"`
	Input    string              `json:"input"`
	CalledAt time.Time           `json:"calledAt"`
	Answered bool                `json:"answered"`
	Failed   bool                `json:"failed"`
	Output   string              `json:"output"`
	Files    []importHistoryFile `json:"files"`
	Keys     map[string]string   `json:"keys"`
}

type importHistoryReference struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Label string `json:"label"`
	URL   string `json:"url"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

// importHistoryKey is the import's equality rule over two histories: equal
// keys mean the same messages, in the same order, with the same restorable
// content. Times compare as instants, and an absent list equals an empty one.
func importHistoryKey(messages []entity.Message) (string, error) {
	files := func(in []valueobject.Attachment) []importHistoryFile {
		out := make([]importHistoryFile, 0, len(in))
		for _, a := range in {
			out = append(out, importHistoryFile{MediaType: a.MediaType(), URI: a.URI(), Name: a.Name()})
		}
		return out
	}
	rows := make([]importHistoryMessage, 0, len(messages))
	for _, m := range messages {
		row := importHistoryMessage{
			ID: m.ID(), Role: m.Role().String(), Content: m.Content(), CreatedAt: m.CreatedAt().UTC(),
			Finish: m.FinishReason().String(), InterruptCause: m.InterruptCause().String(),
			Heartbeat: m.Heartbeat(), Parts: []importHistoryPart{}, ToolCalls: []importHistoryCall{},
			Attachments: files(m.Attachments()), SentFiles: files(m.SentFiles()), Receipt: string(m.Receipt()),
			DeliveryFailures: append([]valueobject.DeliveryFailure{}, m.DeliveryFailures()...),
			References:       []importHistoryReference{},
			Annotations:      append([]valueobject.Annotation{}, m.Annotations()...),
		}
		switch m.Role() {
		case enum.RoleUser:
			relay, chat := m.Relay(), m.Chat()
			user := &importHistoryUser{
				UserType: m.UserType().String(), InputID: m.InputID(), Steer: m.Steer(),
				Event: m.Event(), Handoff: m.Handoff(), Dispatch: m.Dispatch(),
				Chat: importHistoryChat{Channel: chat.Channel, Sender: chat.Sender, Owner: chat.Owner, Quote: chat.Quote, Lost: chat.Lost},
			}
			if relay.ID != "" {
				user.Relay = [3]string{relay.ID, relay.Label, relay.Title}
			}
			if f, ok := m.BindingFallback(); ok {
				user.BindingFallback = &f
			}
			if g, ok := m.GuardFeedback(); ok {
				user.Guard = &g
			}
			row.User = user
		case enum.RoleAssistant:
			row.Assistant = &importHistoryAssistant{Author: m.Author(), TurnStats: m.TurnStats(), NoReply: m.NoReply()}
		}
		for _, p := range m.Parts() {
			part := importHistoryPart{Kind: p.Kind, Text: p.Text, ToolCallID: p.ToolCallID, SteerInput: p.SteerInput, Files: files(p.SteerAttachments)}
			if p.Kind == entity.MessagePartMedia {
				a, ok := p.Media()
				if !ok {
					// The export leaves an unreadable media part out.
					continue
				}
				part.Text, part.Files = "", files([]valueobject.Attachment{a})
			}
			row.Parts = append(row.Parts, part)
		}
		for _, t := range m.ToolCalls() {
			call := importHistoryCall{
				ID: t.ID(), Name: t.Name(), Type: t.Type().String(), Input: t.Input(), CalledAt: t.CallAt().UTC(),
				Answered: t.HasOutput(), Files: files(t.OutputAttachments()), Keys: entity.SubagentKeys(t.OptionalContent()),
			}
			if call.Answered {
				call.Output, call.Failed = t.Output(), t.Failed()
			}
			row.ToolCalls = append(row.ToolCalls, call)
		}
		for _, r := range m.References() {
			row.References = append(row.References, importHistoryReference{Kind: r.Kind().String(), ID: r.ID(), Label: r.Label(), URL: r.URL(), Start: r.Start(), End: r.End()})
		}
		rows = append(rows, row)
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}
