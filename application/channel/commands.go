package appchannel

import (
	"context"
	"fmt"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

const helpText = `NusaShell commands:
/new — start a new thread for this chat
/use — list models and agents; /use <name>[/<model>] switches the next reply
/room — show this chat's thread; /room @label links this chat to another thread
/status — show the thread, its model or agent, and whether it is working
/stop — stop the running reply
/approve [id] · /deny [id] — answer the agent's permission requests
In a group, /new, /stop, /room, /use, /approve, and /deny are owner-only.
Anything else goes to the thread.`

// parseCommand splits "/cmd@bot arg1 arg2" into its lowercased name and
// arguments. ok is false for text that is not a command.
func parseCommand(text string) (cmd string, args []string, ok bool) {
	if !strings.HasPrefix(text, "/") {
		return "", nil, false
	}
	fields := strings.Fields(text)
	cmd = strings.ToLower(strings.TrimPrefix(fields[0], "/"))
	if at := strings.IndexByte(cmd, '@'); at >= 0 {
		cmd = cmd[:at] // Telegram appends the bot name in groups
	}
	return cmd, fields[1:], cmd != ""
}

// groupOwnerCommands are the commands only the owner may run in a group.
var groupOwnerCommands = map[string]bool{
	"new": true, "stop": true, "cancel": true, "room": true, "use": true, "approve": true, "deny": true,
}

// command runs one of this package's commands. It reports false for a
// command it does not know, which then reaches the room as text — agents
// have slash commands of their own.
func (a *App) command(ctx context.Context, in dservice.InboundMessage, convID, cmd string, args []string) bool {
	// In a group the allowlist admits every member, so commands that change
	// the room or answer its permissions stay the owner's. A member's attempt
	// is answered only when it was written to this account; otherwise it is
	// someone's command for another tool and passes in silence.
	if in.Group && !in.FromOwner && groupOwnerCommands[cmd] {
		if in.Addressed {
			a.reply(ctx, in.Chat, "Only the owner can use /"+cmd+" in a group.")
		}
		return true
	}
	// In a private chat the same owner-only commands refuse a non-owner
	// sender: linking the chat elsewhere or answering the owner's prompts
	// are the owner's calls, not any admitted contact's.
	if !in.Group && !in.FromOwner {
		switch cmd {
		case "room":
			if len(args) > 0 {
				a.reply(ctx, in.Chat, "Only the owner can use /room to link another thread.")
				return true
			}
		case "approve", "deny":
			a.reply(ctx, in.Chat, "Only the owner can answer approvals.")
			return true
		}
	}
	chat := in.Chat
	switch cmd {
	case "help", "start":
		a.reply(ctx, chat, helpText)
	case "new":
		if a.residentFor(in) != "" {
			a.reply(ctx, chat, "This chat is NusaBoss — it keeps one thread. Ask NusaBoss to start new work, or open a thread on the web.")
			return true
		}
		if convID != "" {
			a.runner.Cancel(convID)
		}
		if err := a.links.Delete(ctx, chat); err != nil {
			a.reply(ctx, chat, "Could not start over: "+err.Error())
			return true
		}
		a.syncMenu(ctx, chat, nil)
		a.reply(ctx, chat, "OK — your next message starts a new thread. The old one stays on the web.")
	case "stop", "cancel":
		if convID == "" || !a.runner.Cancel(convID) {
			a.reply(ctx, chat, "Nothing is running.")
			return true
		}
		a.reply(ctx, chat, "Stopping…")
	case "status":
		a.status(ctx, chat, convID)
	case "room":
		a.room(ctx, in, convID, args)
	case "use":
		a.use(ctx, chat, convID, args)
	case "approve", "deny":
		a.approval(ctx, chat, convID, cmd == "approve", args)
	default:
		return false
	}
	return true
}

func (a *App) status(ctx context.Context, chat valueobject.ChatRef, convID string) {
	if convID == "" {
		a.reply(ctx, chat, "This chat has no thread yet — send a message to start one.")
		return
	}
	info, err := a.rooms.Info(ctx, convID)
	if err != nil {
		a.reply(ctx, chat, "This chat's thread is not there anymore. Send a message to start a new one, or /new.")
		return
	}
	rt := Runtime{Kind: info.Kind(), AgentID: info.AgentID, ProviderID: info.ProviderID, ModelID: info.ModelID}
	state := "idle"
	if a.runner.Busy(convID) {
		state = "working"
	}
	lines := []string{"Thread: " + firstNonEmpty(info.Title, "Untitled")}
	if info.Label != "" {
		lines = append(lines, "Label: @"+info.Label)
	}
	switch {
	case info.ComboID != "":
		on := "Runs on: " + a.comboName(ctx, info.ComboID) + " (model combo)"
		if info.ProviderID != "" || rt.Kind.MirrorsAgentCommands() {
			on += ", last answered by " + rt.String()
		}
		lines = append(lines, on)
	case !rt.empty():
		lines = append(lines, "Runs on: "+rt.String())
	}
	if next, ok := a.peekNext(convID); ok {
		lines = append(lines, "Next reply: "+next.String())
	}
	lines = append(lines, "State: "+state)
	a.reply(ctx, chat, strings.Join(lines, "\n"))
}

// comboName is how the owner knows a combo; its id when it is not listed.
func (a *App) comboName(ctx context.Context, id string) string {
	if choices, err := a.catalog.Choices(ctx); err == nil {
		for _, c := range choices {
			if c.Runtime.Combo != "" && c.Runtime.ModelID == id {
				return c.Runtime.Combo
			}
		}
	}
	return id
}

// room shows or switches the thread this chat talks to.
func (a *App) room(ctx context.Context, in dservice.InboundMessage, convID string, args []string) {
	chat := in.Chat
	if len(args) == 0 {
		if convID == "" {
			a.reply(ctx, chat, "This chat has no thread yet. /room @label links it to an existing one.")
			return
		}
		info, err := a.rooms.Info(ctx, convID)
		if err != nil {
			a.reply(ctx, chat, "This chat's thread is not there anymore.")
			return
		}
		label := "(no label)"
		if info.Label != "" {
			label = "@" + info.Label
		}
		a.reply(ctx, chat, fmt.Sprintf("This chat talks to %s — %s.", label, firstNonEmpty(info.Title, "Untitled")))
		return
	}
	if a.residentFor(in) != "" {
		a.reply(ctx, chat, "This chat is NusaBoss and stays linked to it. Ask NusaBoss to pass a message to another thread.")
		return
	}
	want := valueobject.NormalizeLabel(args[0])
	infos, err := a.rooms.List(ctx)
	if err != nil {
		a.reply(ctx, chat, "Could not look up threads: "+err.Error())
		return
	}
	for _, info := range infos {
		if info.Label != "" && info.Label == want {
			if err := a.link(ctx, in, info.ID); err != nil {
				a.reply(ctx, chat, "Could not link this chat: "+err.Error())
				return
			}
			a.syncMenu(ctx, chat, a.rooms.AgentCommands(ctx, info.ID))
			a.reply(ctx, chat, fmt.Sprintf("This chat now talks to @%s — %s.", info.Label, firstNonEmpty(info.Title, "Untitled")))
			return
		}
	}
	a.reply(ctx, chat, fmt.Sprintf("No thread is labeled @%s. Labels are shown next to each thread's title on the web.", want))
}

// use lists runtimes, or picks one for the room's next reply.
func (a *App) use(ctx context.Context, chat valueobject.ChatRef, convID string, args []string) {
	choices, err := a.catalog.Choices(ctx)
	if err != nil {
		a.reply(ctx, chat, "Could not list models: "+err.Error())
		return
	}
	if len(args) == 0 {
		if len(choices) == 0 {
			a.reply(ctx, chat, "No model or agent is set up yet.")
			return
		}
		lines := []string{"Pick one with /use <name>:"}
		for _, c := range choices {
			lines = append(lines, "• "+useName(c.Runtime)+" — "+c.Name)
		}
		a.reply(ctx, chat, strings.Join(lines, "\n"))
		return
	}
	want := strings.ToLower(args[0])
	for _, c := range choices {
		if strings.ToLower(useName(c.Runtime)) != want && !(c.Runtime.Kind.MirrorsAgentCommands() && strings.ToLower(c.Runtime.AgentID) == want) {
			continue
		}
		key := convID
		if key == "" {
			key = "chat:" + chat.Key()
		}
		a.mu.Lock()
		a.next[key] = c.Runtime
		a.mu.Unlock()
		a.reply(ctx, chat, "OK — the next reply runs on "+c.Runtime.String()+".")
		return
	}
	a.reply(ctx, chat, fmt.Sprintf("Nothing is called %q. Send /use to see the list.", args[0]))
}

// useName is how a runtime is typed after /use: the agent id, the agent id
// and model, provider/model, or combo/ with the combo's name, whose spaces
// become dashes.
func useName(r Runtime) string {
	if r.Kind.MirrorsAgentCommands() {
		if r.ModelID != "" {
			return r.AgentID + "/" + r.ModelID
		}
		return r.AgentID
	}
	if r.Combo != "" {
		return valueobject.ComboProviderID + "/" + strings.ToLower(strings.Join(strings.Fields(r.Combo), "-"))
	}
	return r.ProviderID + "/" + r.ModelID
}

func (a *App) peekNext(convID string) (Runtime, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	rt, ok := a.next[convID]
	return rt, ok
}

// approval lists the room's open permission requests, or answers one by
// the prefix of its id.
func (a *App) approval(ctx context.Context, chat valueobject.ChatRef, convID string, allow bool, args []string) {
	if convID == "" {
		a.reply(ctx, chat, "This chat has no thread yet.")
		return
	}
	pending := a.rooms.PendingApprovals(convID)
	if len(pending) == 0 {
		a.reply(ctx, chat, "Nothing is waiting for an answer.")
		return
	}
	verb := "/deny"
	if allow {
		verb = "/approve"
	}
	if len(args) == 0 {
		if len(pending) == 1 {
			args = []string{shortID(pending[0].ID())}
		} else {
			lines := []string{"Waiting for an answer:"}
			for _, r := range pending {
				lines = append(lines, fmt.Sprintf("• %s — %s", shortID(r.ID()), firstNonEmpty(r.Title(), r.Action().String())))
			}
			lines = append(lines, "Reply "+verb+" <id>.")
			a.reply(ctx, chat, strings.Join(lines, "\n"))
			return
		}
	}
	prefix := strings.ToLower(args[0])
	var match []valueobject.ApprovalRequest
	for _, r := range pending {
		if strings.HasPrefix(shortIDFull(r.ID()), prefix) {
			match = append(match, r)
		}
	}
	if len(match) != 1 {
		a.reply(ctx, chat, fmt.Sprintf("%q matches %d requests. Send %s alone to list them.", prefix, len(match), verb))
		return
	}
	r := match[0]
	want := []enum.ApprovalChoice{enum.ApprovalRejectOnce, enum.ApprovalRejectAlways}
	if allow {
		want = []enum.ApprovalChoice{enum.ApprovalAllowOnce, enum.ApprovalAllowAlways}
	}
	for _, choice := range want {
		for _, o := range r.Options() {
			if o.Choice != choice {
				continue
			}
			if err := a.rooms.Approve(convID, r.ID(), o.ID); err != nil {
				a.reply(ctx, chat, "Could not answer: "+err.Error())
				return
			}
			a.reply(ctx, chat, "Answered: "+o.Name+".")
			return
		}
	}
	a.reply(ctx, chat, "That request offers no such answer; answer it on the web.")
}

func shortIDFull(id string) string { return strings.ToLower(strings.TrimPrefix(id, "apr_")) }

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}
