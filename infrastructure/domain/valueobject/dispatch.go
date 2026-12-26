package valueobject

import "strings"

// Dispatch sources: who sent a prompt NusaShell itself put in a room.
const (
	DispatchSourceAutomation = "automation"
	DispatchSourceBoard      = "board"
)

// DispatchBy is who assigned a board ticket, stored with lowercase keys.
// BoardActor itself carries no JSON tags, so this is the stored shape.
type DispatchBy struct {
	Kind string `json:"kind,omitempty"`
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
}

// Dispatch is the provenance of a prompt an automation or the project board
// sent into a room. Like a relay it rides the message as its own record: the
// body is the prompt alone, and the head a model reads is rendered from this
// record at request time, never stored.
type Dispatch struct {
	Source    string      `json:"source"`
	ID        string      `json:"id,omitempty"`
	Name      string      `json:"name,omitempty"`
	Ref       string      `json:"ref,omitempty"`
	ProjectID string      `json:"projectId,omitempty"`
	By        *DispatchBy `json:"by,omitempty"`
}

// NewAutomationDispatch names the automation that sent the prompt. The name
// is cleaned the way a relay title is.
func NewAutomationDispatch(id, name string) Dispatch {
	return Dispatch{Source: DispatchSourceAutomation, ID: strings.TrimSpace(id), Name: cleanRelayTitle(name)}
}

// NewBoardDispatch names the ticket the board opened the thread for. by is
// the owner or the thread that assigned it; a zero actor leaves By unset.
func NewBoardDispatch(ticketID, ref, title, projectID string, by BoardActor) Dispatch {
	d := Dispatch{
		Source: DispatchSourceBoard, ID: strings.TrimSpace(ticketID),
		Name: cleanRelayTitle(title), Ref: strings.TrimSpace(ref), ProjectID: strings.TrimSpace(projectID),
	}
	if !by.IsZero() {
		d.By = &DispatchBy{Kind: by.Kind, ID: by.ID, Name: cleanRelayTitle(by.Name)}
	}
	return d
}

// Set reports whether the record names a dispatch at all.
func (d Dispatch) Set() bool { return d.Source != "" }

// Head is the text a model reads above a dispatched prompt.
func (d Dispatch) Head() string {
	switch d.Source {
	case DispatchSourceAutomation:
		return automationHead(d)
	case DispatchSourceBoard:
		return boardHead(d)
	}
	return ""
}

func automationHead(d Dispatch) string {
	open := "[From an automation]"
	switch {
	case d.Name != "" && d.ID != "":
		open = `[From automation "` + d.Name + `" (` + d.ID + `)]`
	case d.Name != "":
		open = `[From automation "` + d.Name + `"]`
	case d.ID != "":
		open = "[From automation (" + d.ID + ")]"
	}
	return open + "\n[The automation sent this prompt by itself; the owner did not type it now.]\n\n"
}

func boardHead(d Dispatch) string {
	open := "[From the project board]"
	ticket := ""
	switch {
	case d.Ref != "" && d.Name != "" && d.ID != "":
		ticket = "ticket " + d.Ref + ` "` + d.Name + `" (` + d.ID + `)`
	case d.Ref != "" && d.Name != "":
		ticket = "ticket " + d.Ref + ` "` + d.Name + `"`
	case d.Ref != "" && d.ID != "":
		ticket = "ticket " + d.Ref + " (" + d.ID + ")"
	case d.Name != "" && d.ID != "":
		ticket = `"` + d.Name + `" (` + d.ID + `)`
	case d.Ref != "":
		ticket = "ticket " + d.Ref
	case d.Name != "":
		ticket = `"` + d.Name + `"`
	case d.ID != "":
		ticket = "(" + d.ID + ")"
	}
	by := d.AssignedBy()
	switch {
	case ticket != "" && by != "":
		open = "[From the project board: " + ticket + ", assigned by " + by + "]"
	case ticket != "":
		open = "[From the project board: " + ticket + "]"
	case by != "":
		open = "[From the project board, assigned by " + by + "]"
	}
	return open + "\n[The board opened this thread for the ticket; the owner did not type this message.]\n\n"
}

// AssignedBy is who assigned the ticket, as a head and a From() line name
// them. Unknown leaves the clause out; the owner is "the owner".
func (d Dispatch) AssignedBy() string {
	by := d.By
	if by == nil || by.Kind == "" {
		return ""
	}
	if by.Kind == BoardActorKindOwner {
		return "the owner"
	}
	name := strings.TrimSpace(by.Name)
	if name != "" && by.ID != "" {
		return name + " (" + by.ID + ")"
	}
	if name != "" {
		return name
	}
	return by.ID
}

// NormalizeDispatch rebuilds a stored or imported record through the
// constructors, so a name cannot carry a newline, a bracket, or more
// than the title bound into a head.
func NormalizeDispatch(d Dispatch) (Dispatch, bool) {
	switch d.Source {
	case DispatchSourceAutomation:
		return NewAutomationDispatch(d.ID, d.Name), true
	case DispatchSourceBoard:
		var by BoardActor
		if d.By != nil {
			by = BoardActor{Kind: d.By.Kind, ID: d.By.ID, Name: d.By.Name}
		}
		return NewBoardDispatch(d.ID, d.Ref, d.Name, d.ProjectID, by), true
	}
	return Dispatch{}, false
}
