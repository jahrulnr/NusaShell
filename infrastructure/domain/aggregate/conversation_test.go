package aggregate

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func mustConv(t *testing.T) *Conversation {
	t.Helper()
	c, err := NewConversation("conv-1")
	if err != nil {
		t.Fatalf("NewConversation: %v", err)
	}
	return c
}

func TestNewConversation(t *testing.T) {
	if _, err := NewConversation("../bad"); err == nil {
		t.Fatal("expected error for path-element id")
	}
	minted, err := NewConversation("") // empty mints a fresh id
	if err != nil || minted.ID() == "" {
		t.Fatalf("minted id: %q err=%v", minted.ID(), err)
	}
	c := mustConv(t)
	if c.ID() != "conv-1" || c.Last() != nil {
		t.Fatalf("unexpected conversation: %+v", c)
	}
}

func TestConversationEnvironmentBinding(t *testing.T) {
	c := mustConv(t)
	if c.Environment() != enum.EnvironmentLocal {
		t.Fatalf("new room environment = %q, want local", c.Environment())
	}
	if err := c.SetEnvironment(enum.EnvironmentDocker, ""); err != nil {
		t.Fatal(err)
	}
	if c.Environment() != enum.EnvironmentDocker {
		t.Fatalf("environment = %q, want docker", c.Environment())
	}
	if err := c.SetEnvironment(enum.Environment("unregistered"), ""); err == nil {
		t.Fatal("unknown environment must not replace the binding")
	}
	if c.Environment() != enum.EnvironmentDocker {
		t.Fatal("invalid environment changed the binding")
	}
}

func TestConversationEnvironmentTargetBinding(t *testing.T) {
	c := mustConv(t)
	c.SetWorkspace("/rooms/a")
	// local → ssh with a target: the pair changes and the cwd goes with it.
	if err := c.SetEnvironment(enum.EnvironmentSSH, "ssh_1"); err != nil {
		t.Fatal(err)
	}
	if c.EnvironmentTargetID() != "ssh_1" || c.Workspace() != "" {
		t.Fatalf("binding = %q target %q workspace %q", c.Environment(), c.EnvironmentTargetID(), c.Workspace())
	}
	// The same pair again keeps the workspace the room bound since.
	c.SetWorkspace("/remote/b")
	if err := c.SetEnvironment(enum.EnvironmentSSH, "ssh_1"); err != nil {
		t.Fatal(err)
	}
	if c.Workspace() != "/remote/b" {
		t.Fatalf("unchanged pair cleared workspace: %q", c.Workspace())
	}
	// Retargeting clears the cwd chosen for the old target.
	if err := c.SetEnvironment(enum.EnvironmentSSH, "ssh_2"); err != nil {
		t.Fatal(err)
	}
	if c.EnvironmentTargetID() != "ssh_2" || c.Workspace() != "" {
		t.Fatalf("retarget = target %q workspace %q", c.EnvironmentTargetID(), c.Workspace())
	}
	// A target on a non-SSH environment is refused without mutating.
	if err := c.SetEnvironment(enum.EnvironmentLocal, "ssh_1"); err == nil {
		t.Fatal("local accepted a target")
	}
	if c.Environment() != enum.EnvironmentSSH || c.EnvironmentTargetID() != "ssh_2" {
		t.Fatal("refused target changed the binding")
	}
	// Back to local the pair is legal and clears the workspace again.
	c.SetWorkspace("/remote/c")
	if err := c.SetEnvironment(enum.EnvironmentLocal, ""); err != nil {
		t.Fatal(err)
	}
	if c.EnvironmentTargetID() != "" || c.Workspace() != "" {
		t.Fatalf("local switch = target %q workspace %q", c.EnvironmentTargetID(), c.Workspace())
	}
	// An id the identity rule rejects never lands.
	if err := c.SetEnvironment(enum.EnvironmentSSH, "bad/id"); err == nil {
		t.Fatal("invalid target id accepted")
	}
	if c.Environment() != enum.EnvironmentLocal {
		t.Fatal("invalid target changed the environment")
	}
}

func TestConversationAppendLast(t *testing.T) {
	c := mustConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	c.Append(m)
	if c.Last() == nil || c.Last().Content() != "hi" {
		t.Fatal("Last did not return appended message")
	}
}

func TestConversationEstimatedTokens(t *testing.T) {
	c := mustConv(t)
	c.SetSystemPrompt(strings.Repeat("s", 400)) // ~100 tokens

	m, _ := entity.NewMessage(enum.RoleUser, strings.Repeat("x", 400))
	m.SetOptionalContent("gemini.thought_signature", strings.Repeat("s", 40))
	a, _ := valueobject.NewAttachment("https://x/i.png", "image/png")
	m.AddAttachment(a)
	c.Append(m)

	// Tool-produced media bills like a message attachment — a media-heavy
	// history must still trip the compaction budget.
	am, _ := entity.NewMessage(enum.RoleAssistant, "")
	tc, _ := entity.NewToolCall("c1", "read_media", strings.Repeat("i", 40), enum.TooltypeOrigin)
	tc.SetStoredOutput(strings.Repeat("o", 40), "")
	tc.SetOutputAttachments([]valueobject.Attachment{a})
	am.AddToolCall(tc)
	c.Append(am)

	// Provider context includes the untrusted evidence envelope; media
	// contributes a flat estimate independent of text length.
	want := (400+400+40+40+len(tc.OutputWithUntrustedTag()))/4 + 2*attachmentTokenEstimate
	if got := c.EstimatedTokens(); got != want {
		t.Fatalf("EstimatedTokens = %d, want %d", got, want)
	}
}

func TestConversationMediaCount(t *testing.T) {
	c := mustConv(t)
	img, _ := valueobject.NewAttachment("file://shot.png", "image/png")
	audio, _ := valueobject.NewAttachment("file://clip.mp3", "audio/mpeg")

	user, _ := entity.NewMessage(enum.RoleUser, "look")
	user.AddAttachment(img)
	user.AddAttachment(audio)
	c.Append(user)

	am, _ := entity.NewMessage(enum.RoleAssistant, "")
	tc, _ := entity.NewToolCall("c1", "read_media", `{}`, enum.TooltypeOrigin)
	tc.SetStoredOutput("loaded", "")
	tc.SetOutputAttachments([]valueobject.Attachment{img, img})
	am.AddToolCall(tc)
	c.Append(am)

	if got := c.MediaCount(enum.ModalityImage); got != 3 {
		t.Fatalf("image count = %d, want 3", got)
	}
	if got := c.MediaCount(enum.ModalityAudio); got != 1 {
		t.Fatalf("audio count = %d, want 1", got)
	}
	if got := c.MediaCount(enum.ModalityVideo); got != 0 {
		t.Fatalf("video count = %d, want 0", got)
	}
}

func TestConversationNeedCompaction(t *testing.T) {
	c := mustConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, strings.Repeat("x", 400))
	c.Append(m) // 100 tokens

	if c.NeedCompaction(0) {
		t.Fatal("zero budget must fail open")
	}
	if !c.NeedCompaction(100) {
		t.Fatal("estimate at budget must trigger")
	}
	if c.NeedCompaction(101) {
		t.Fatal("estimate below budget must not trigger")
	}
}

func TestConversationCompact(t *testing.T) {
	c := mustConv(t)
	for _, txt := range []string{"m1", "m2", "m3", "m4"} {
		m, _ := entity.NewMessage(enum.RoleUser, txt)
		c.Append(m)
	}
	sum, _ := entity.NewMessage(enum.RoleUser, "SUMMARY")
	sum.SetUserType(enum.LLMUserTypeSystem)
	c.Compact(sum, 2, c.Messages()[2:])

	msgs := c.Messages()
	if len(msgs) != 3 || msgs[0].Content() != "SUMMARY" ||
		msgs[1].Content() != "m3" || msgs[2].Content() != "m4" {
		t.Fatalf("compact produced %+v", msgs)
	}

	c.Compact(sum, -5, c.Messages())
	if got := c.Messages(); len(got) != 4 || got[0].Content() != "SUMMARY" {
		t.Fatalf("negative dropBefore must clamp to 0, got %+v", got)
	}
	c.Compact(sum, 99, nil)
	if got := c.Messages(); len(got) != 1 || got[0].Content() != "SUMMARY" {
		t.Fatalf("overflow dropBefore must clamp to len, got %+v", got)
	}
}

// dropBefore is normalized and then discarded — the method trusts the
// caller's retained tail blindly, so a mismatch silently produces the
// wrong history while the repository's own invariant ("retained must be
// exactly the live tail (dropBefore onward)") is enforced at write time.
// The aggregate owns the same operation: a tail that does not match
// dropBefore must be derived or refused, never applied as-is.
func TestConversationCompactEnforcesDropBefore(t *testing.T) {
	c := mustConv(t)
	for _, txt := range []string{"m1", "m2", "m3", "m4"} {
		m, _ := entity.NewMessage(enum.RoleUser, txt)
		c.Append(m)
	}
	sum, _ := entity.NewMessage(enum.RoleUser, "SUMMARY")
	sum.SetUserType(enum.LLMUserTypeSystem)
	// Caller claims dropBefore=2 but passes a tail starting at 3 — m3 is
	// dropped with no error anywhere in the domain path.
	c.Compact(sum, 2, c.Messages()[3:])
	if got := c.Messages(); len(got) != 3 || got[1].Content() != "m3" {
		t.Fatalf("dropBefore=2 must retain messages[2:], got %+v", got)
	}
}

func TestManualCompactWhileTailExceedsKeep(t *testing.T) {
	c := mustConv(t)
	for _, role := range []enum.Role{enum.RoleUser, enum.RoleAssistant, enum.RoleUser, enum.RoleAssistant} {
		m, _ := entity.NewMessage(role, "previous turn")
		c.Append(m)
	}
	if !c.CanManualCompact(2) {
		t.Fatal("history longer than the keep-tail should be foldable")
	}
	checkpoint, _ := entity.NewMessage(enum.RoleUser, "checkpoint")
	checkpoint.SetUserType(enum.LLMUserTypeSystem)
	c.Compact(checkpoint, 2, c.Messages()[2:])
	// checkpoint + kept tail is still longer than keepTail, so an explicit
	// fold remains available instead of failing the button.
	if !c.CanManualCompact(2) {
		t.Fatal("checkpoint plus a longer tail should stay foldable")
	}
	if c.CanManualCompact(3) {
		t.Fatal("a tail that fits in the keep window is not foldable")
	}
}

func TestConversationAddUsageAccumulates(t *testing.T) {
	c := mustConv(t)
	u1, _ := valueobject.NewUsage(100, 0, 0, 50)
	u2, _ := valueobject.NewUsage(200, 10, 0, 60)
	c.AddUsage(u1)
	c.AddUsage(u2)
	if c.Usage().Total() != 420 {
		t.Fatalf("accumulated total = %d, want 420", c.Usage().Total())
	}
}

func agentRoom(t *testing.T) *Conversation {
	t.Helper()
	c := mustConv(t)
	if err := c.BindAgent("claude"); err != nil {
		t.Fatal(err)
	}
	c.SetAgentSession("sess-1")
	return c
}

func report(t *testing.T, used int) valueobject.AgentContext {
	t.Helper()
	a, err := valueobject.NewAgentContext(used, 200_000, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestAgentContextReportBelongsToTheAgentSession(t *testing.T) {
	c := agentRoom(t)
	c.ReportAgentContext(report(t, 1000))
	c.ReportAgentContext(report(t, 2500))
	if c.AgentContext().Used() != 2500 {
		t.Fatalf("a later report must replace the earlier one, got %d", c.AgentContext().Used())
	}

	// The same session keeps its report; a different one starts clean.
	c.SetAgentSession("sess-1")
	if c.AgentContext().IsZero() {
		t.Fatal("re-recording the same session dropped its report")
	}
	c.SetAgentSession("sess-2")
	if !c.AgentContext().IsZero() {
		t.Fatal("a new session kept the old session's report")
	}

	// Anything that forgets the session forgets what it reported.
	for name, forget := range map[string]func(*Conversation){
		"rewrite":     func(c *Conversation) { c.ForgetAgentSession() },
		"other agent": func(c *Conversation) { _ = c.BindAgent("codex") },
		"unbind":      func(c *Conversation) { c.UnbindAgent() },
	} {
		c := agentRoom(t)
		c.ReportAgentContext(report(t, 1000))
		forget(c)
		if !c.AgentContext().IsZero() {
			t.Errorf("%s kept the report", name)
		}
	}
}

func TestModelRoomIgnoresAnAgentReport(t *testing.T) {
	c := mustConv(t)
	c.ReportAgentContext(report(t, 1000))
	if !c.AgentContext().IsZero() {
		t.Fatal("a room with no agent has no agent session to report on")
	}
}

func BenchmarkConversationEstimatedTokens(b *testing.B) {
	for _, outBytes := range []int{32 << 10, 64 << 10} {
		b.Run(fmt.Sprintf("output=%dKiB", outBytes>>10), func(b *testing.B) {
			c, _ := NewConversation("conv")
			for range 200 {
				m, _ := entity.NewMessage(enum.RoleUser, strings.Repeat("x", 2000))
				tc, _ := entity.NewToolCall("id", "name", strings.Repeat("i", 500), enum.TooltypeOrigin)
				tc.SetOutput(strings.Repeat("o", outBytes))
				m.AddToolCall(tc)
				c.Append(m)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				_ = c.EstimatedTokens()
			}
		})
	}
}

func titledRoom(t *testing.T, first string) *Conversation {
	t.Helper()
	c := agentRoom(t)
	m, _ := entity.NewMessage(enum.RoleUser, first)
	c.Append(m)
	c.SetTitle(strings.TrimSpace(first))
	return c
}

// A fold's checkpoint is not an owner message, so it never stands in for the
// first line the room was named after.
func TestTitleIsDefaultIgnoresTheCheckpoint(t *testing.T) {
	c := mustConv(t)
	checkpoint, err := entity.NewMessage(enum.RoleUser, "CHECKPOINT: sealed seam")
	if err != nil {
		t.Fatal(err)
	}
	checkpoint.SetUserType(enum.LLMUserTypeCompaction)
	c.Append(checkpoint)
	first, err := entity.NewMessage(enum.RoleUser, "hello there")
	if err != nil {
		t.Fatal(err)
	}
	c.Append(first)
	c.SetTitle("hello there")
	if !c.TitleIsDefault() {
		t.Fatal("the checkpoint must not be read as the owner's first line")
	}
}

func TestTitleIsDefaultUntilSomeoneNamesTheRoom(t *testing.T) {
	c := titledRoom(t, "  fix the login bug \n")
	if !c.TitleIsDefault() {
		t.Fatal("the first message, trimmed, is the default title")
	}
	c.SetTitle("Login bug")
	if c.TitleIsDefault() {
		t.Fatal("a renamed room kept reading as default")
	}
	if mustConv(t).TitleIsDefault() {
		t.Fatal("a room with no message has no default title")
	}
}

func TestTitleNeverCarriesAMessageBody(t *testing.T) {
	// The relay-echo bug: a first message that is a whole prompt became
	// the room's title verbatim, and relayHead copied it onward.
	c := titledRoom(t, "first line\nsecond line\n"+strings.Repeat("x", 200))
	if c.Title() != "first line" {
		t.Fatalf("title kept a message body: %q", c.Title())
	}
	if !c.TitleIsDefault() {
		t.Fatal("a normalized default stopped reading as default")
	}
	c.SetTitle("start\n" + strings.Repeat("word ", 40))
	if title := c.Title(); strings.Contains(title, "\n") || len([]rune(title)) > 80 {
		t.Fatalf("title = %q (%d runes)", title, len([]rune(title)))
	}
}

func TestAgentNamesARoomNobodyNamed(t *testing.T) {
	c := titledRoom(t, "fix the login bug")
	if !c.AdoptAgentTitle("  Login\n  bug  ") || c.Title() != "Login bug" || c.AgentTitle() != "Login bug" {
		t.Fatalf("title = %q, agent title = %q", c.Title(), c.AgentTitle())
	}
	// The agent may rename what it named before.
	if !c.AdoptAgentTitle("Login bug: session cookie") || c.Title() != "Login bug: session cookie" {
		t.Fatalf("an agent could not rename its own title: %q", c.Title())
	}
	if c.AdoptAgentTitle("Login bug: session cookie") {
		t.Fatal("the same title reported a change")
	}
	// The owner's name wins over anything the agent says later.
	c.SetTitle("My name for it")
	if c.AdoptAgentTitle("Agent's idea") || c.Title() != "My name for it" {
		t.Fatalf("an agent renamed what the owner named: %q", c.Title())
	}
}

func TestAgentTitleNeedsAnAgentRoomAndAWord(t *testing.T) {
	model := mustConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hello")
	model.Append(m)
	model.SetTitle("hello")
	if model.AdoptAgentTitle("Something") {
		t.Fatal("a model room took an agent's title")
	}
	room := titledRoom(t, "hello")
	if room.AdoptAgentTitle(" \n ") || room.Title() != "hello" {
		t.Fatal("a blank title was adopted")
	}
	long := room.AdoptAgentTitle(strings.Repeat("é", 500))
	if !long || len([]rune(room.Title())) != 80 {
		t.Fatalf("a long title was not bounded: %d runes", len([]rune(room.Title())))
	}
}

func TestAgentDefaultsAndAutoStart(t *testing.T) {
	a, err := NewAgent("claude", "Claude", "claude-agent-acp", nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if a.AutoStart() || a.Defaults() != nil {
		t.Fatal("a new agent starts on demand with no defaults")
	}
	a.SetAutoStart(true)
	if err := a.SetDefaults(valueobject.ConfigSelections{{ID: "mode", Value: "plan"}, {ID: "thought_level", Value: "high"}}); err != nil {
		t.Fatal(err)
	}
	if v, _ := a.Defaults().Value("mode"); !a.AutoStart() || v != "plan" {
		t.Fatalf("defaults = %v", a.Defaults())
	}
	// The aggregate hands out copies.
	a.Defaults()[0].Value = "tampered"
	if v, _ := a.Defaults().Value("mode"); v != "plan" {
		t.Fatal("defaults were shared with the caller")
	}
	for name, bad := range map[string]valueobject.ConfigSelections{
		"blank id":    {{ID: " ", Value: "x"}},
		"empty value": {{ID: "mode", Value: ""}},
		"long id":     {{ID: strings.Repeat("i", 129), Value: "x"}},
	} {
		if err := a.SetDefaults(bad); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

// Session-option picks are keyed by the active model's base id: switching models
// reads another bucket, and switching back restores the first model's picks.
func TestAgentOptionsPerModel(t *testing.T) {
	c := agentRoom(t)
	c.SetModelID("grok-4.7")
	if err := c.SetAgentOption("fast", "true"); err != nil {
		t.Fatal(err)
	}
	c.SetModelID("composer-2.5")
	if got, _ := c.AgentOptions().Value("fast"); got != "" {
		t.Fatalf("composer bucket leaked grok pick %q", got)
	}
	c.SetModelID("grok-4.7")
	if got, _ := c.AgentOptions().Value("fast"); got != "true" {
		t.Fatalf("grok pick after switch back = %q, want true", got)
	}
	if m := c.AgentOptionsByModel(); len(m["grok-4.7"]) != 1 || m["grok-4.7"][0].Value != "true" {
		t.Fatalf("stored map = %+v", m)
	}
}

// Binding another agent clears every model's session-option picks.
func TestBindAgentClearsAgentOptionsByModel(t *testing.T) {
	c := agentRoom(t)
	c.SetModelID("grok-4.7")
	_ = c.SetAgentOption("fast", "true")
	c.SetModelID("composer-2.5")
	_ = c.SetAgentOption("mode", "build")
	if err := c.BindAgent("codex"); err != nil {
		t.Fatal(err)
	}
	if len(c.AgentOptionsByModel()) != 0 {
		t.Fatalf("rebind left picks %+v", c.AgentOptionsByModel())
	}
}

// Stored picks are ordered: a room pick for an id already recorded keeps its
// place, a new id appends, and clearing removes only that entry.
func TestSetAgentOptionKeepsApplyOrder(t *testing.T) {
	c, err := NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.BindAgent("a_x"); err != nil {
		t.Fatal(err)
	}
	for _, p := range [][2]string{{"mode", "plan"}, {"effort", "high"}, {"strict", "true"}, {"mode", "build"}} {
		if err := c.SetAgentOption(p[0], p[1]); err != nil {
			t.Fatal(err)
		}
	}
	got := c.AgentOptions()
	want := valueobject.ConfigSelections{
		{ID: "mode", Value: "build"}, {ID: "effort", Value: "high"}, {ID: "strict", Value: "true"},
	}
	if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("picks = %v, want %v", got, want)
	}
	if err := c.SetAgentOption("effort", ""); err != nil {
		t.Fatal(err)
	}
	if got := c.AgentOptions(); len(got) != 2 || got[0] != want[0] || got[1] != want[2] {
		t.Fatalf("after clear picks = %v", got)
	}
}

// A real switch still clears: binding a DIFFERENT agent drops the provider
// binding and the picks that ride it — model, effort, upstream — because an
// agent picks its own model and reasoning, and a room that kept them would
// show a value nothing applies. Hydration ordering must not lose this.
func TestRebindToADifferentAgentClearsTheProviderPicks(t *testing.T) {
	c := agentRoom(t) // already bound to claude
	c.SetProviderID("anthropic")
	c.SetModelID("claude-haiku-5-5-medium")
	c.SetEffort(enum.EffortXHigh)
	c.SetUpstream("Alpha")
	if err := c.BindAgent("codex"); err != nil {
		t.Fatal(err)
	}
	if c.ProviderID() != "" || c.ModelID() != "" {
		t.Fatalf("provider/model survived a real switch: %q %q", c.ProviderID(), c.ModelID())
	}
	if c.Effort() != enum.EffortDefault && c.Effort() != "" {
		t.Fatalf("effort survived a real switch: %q", c.Effort())
	}
	if c.Upstream() != "" {
		t.Fatalf("upstream survived a real switch: %q", c.Upstream())
	}
}

func TestModelReplaySkipsQuietHeartbeats(t *testing.T) {
	c := mustConv(t)
	add := func(role enum.Role, text string, ev string) {
		m, _ := entity.NewMessage(role, text)
		if ev != "" {
			m.SetUserType(enum.LLMUserTypeEvent)
			m.SetEvent(valueobject.NewSystemEvent(ev, ev, enum.EventRoutine, ev))
		}
		c.Append(m)
	}
	add(enum.RoleUser, "hi", "")
	add(enum.RoleAssistant, "hello", "")
	// Quiet: the event, its tool work, the quiet reply.
	add(enum.RoleUser, "beat 1", valueobject.EventSourceHeartbeat)
	add(enum.RoleAssistant, "", "")
	add(enum.RoleAssistant, valueobject.QuietReply, "")
	// Spoke: kept whole.
	add(enum.RoleUser, "beat 2", valueobject.EventSourceHeartbeat)
	add(enum.RoleAssistant, "Disk is at 95%.", "")
	// Another source's quiet reply is not a heartbeat; kept.
	add(enum.RoleUser, "disk event", "disk")
	add(enum.RoleAssistant, valueobject.QuietReply, "")
	// Quiet again, then a heartbeat still running (no reply yet): kept.
	add(enum.RoleUser, "beat 3", valueobject.EventSourceHeartbeat)
	add(enum.RoleAssistant, valueobject.QuietReply, "")
	add(enum.RoleUser, "beat 4", valueobject.EventSourceHeartbeat)

	var got []string
	for _, m := range c.ModelReplay() {
		got = append(got, m.Content())
	}
	want := []string{"hi", "hello", "beat 2", "Disk is at 95%.", "disk event", valueobject.QuietReply, "beat 4"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("replay = %q, want %q", got, want)
	}
	if len(c.Messages()) != 12 {
		t.Fatalf("stored history changed: %d messages", len(c.Messages()))
	}
	// The estimate counts what is replayed.
	chars := len(c.SystemPrompt())
	for _, s := range want {
		chars += len(s)
	}
	if got := c.EstimatedTokens(); got != chars/4 {
		t.Fatalf("EstimatedTokens = %d, want %d", got, chars/4)
	}
}

// A routine heartbeat copy is the transcript's fold, not dialogue: it stays
// stored for the UI but never reaches model replay or the token estimate —
// the flag decides, not the text, so even non-token content is excluded.
func TestRoutineHeartbeatCopyStaysOutOfReplayAndEstimate(t *testing.T) {
	c := mustConv(t)
	add := func(role enum.Role, text string, hb valueobject.HeartbeatRef) {
		m, _ := entity.NewMessage(role, text)
		m.SetHeartbeat(hb)
		c.Append(m)
	}
	add(enum.RoleUser, "hi", valueobject.HeartbeatRef{})
	add(enum.RoleAssistant, "hello", valueobject.HeartbeatRef{})
	// The routine copy's text is deliberately not the quiet token: the
	// flag, not the prose, is what replay and the estimate read.
	add(enum.RoleAssistant, "the full check report the fold hides", valueobject.HeartbeatRef{Room: "c_watch", Run: "run_1", Routine: true})
	// A finding copy is an ordinary assistant line: replayed and counted.
	add(enum.RoleAssistant, "Disk is at 95%.", valueobject.HeartbeatRef{Room: "c_watch", Run: "run_2"})

	var got []string
	for _, m := range c.ModelReplay() {
		got = append(got, m.Content())
	}
	want := []string{"hi", "hello", "Disk is at 95%."}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("replay = %q, want %q", got, want)
	}
	if len(c.Messages()) != 4 {
		t.Fatalf("stored history changed: %d messages", len(c.Messages()))
	}
	// The estimate counts what is replayed: system prompt plus the three
	// kept lines, the routine copy's runes nowhere.
	chars := len(c.SystemPrompt()) + len("hi") + len("hello") + len("Disk is at 95%.")
	if est := c.EstimatedTokens(); est != chars/4 {
		t.Fatalf("EstimatedTokens = %d, want %d", est, chars/4)
	}
}

// Session options start from the agent's defaults in their stored order: a
// pick of the same id replaces that default in place, and a new pick appends.
func TestAgentSessionOptionsMergePicksInApplyOrder(t *testing.T) {
	a, err := NewAgent("claude", "Claude", "claude-agent-acp", nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetDefaults(valueobject.ConfigSelections{{ID: "mode", Value: "accept-edits"}, {ID: "effort", Value: "low"}}); err != nil {
		t.Fatal(err)
	}
	got := a.SessionOptions(valueobject.ConfigSelections{{ID: "effort", Value: "high"}, {ID: "model", Value: "fake-smart"}})
	want := valueobject.ConfigSelections{{ID: "mode", Value: "accept-edits"}, {ID: "effort", Value: "high"}, {ID: "model", Value: "fake-smart"}}
	if len(got) != len(want) {
		t.Fatalf("options = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("options = %v, want %v", got, want)
		}
	}
}

func TestWatchRoomReplayStartsAtTheLatestHeartbeat(t *testing.T) {
	c := mustConv(t)
	resident, err := NewConversation("conv-resident")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetWatchOf(resident.ID()); err != nil {
		t.Fatal(err)
	}
	add := func(role enum.Role, text string, ev string) {
		m, _ := entity.NewMessage(role, text)
		if ev != "" {
			m.SetUserType(enum.LLMUserTypeEvent)
			m.SetEvent(valueobject.NewSystemEvent(ev, ev, enum.EventRoutine, ev))
		}
		c.Append(m)
	}
	// Two finished runs and one in flight: the replay is the in-flight
	// run only — earlier runs stay stored but are never replayed.
	add(enum.RoleUser, "run one", valueobject.EventSourceHeartbeat)
	add(enum.RoleAssistant, "report one", "")
	add(enum.RoleUser, "run two", valueobject.EventSourceHeartbeat)
	add(enum.RoleAssistant, valueobject.QuietReply, "")
	add(enum.RoleUser, "run three", valueobject.EventSourceHeartbeat)

	var got []string
	for _, m := range c.ModelReplay() {
		got = append(got, m.Content())
	}
	if len(got) != 1 || got[0] != "run three" {
		t.Fatalf("replay = %q, want only the latest run", got)
	}
	if len(c.Messages()) != 5 {
		t.Fatalf("stored history changed: %d messages", len(c.Messages()))
	}
}

// ReplayWindow is the room's replay before the model fold: a delegated
// call stays a call with its output, and the reply keeps its own text —
// ModelReplay is the view that folds them for a model runtime.
func TestReplayWindowSkipsTheModelFold(t *testing.T) {
	c := mustConv(t)
	ask, _ := entity.NewMessage(enum.RoleUser, "run it")
	c.Append(ask)
	reply, _ := entity.NewMessage(enum.RoleAssistant, "done")
	reply.SetAuthor(valueobject.Author{AgentID: "devin", ModelID: "swe"})
	call, err := entity.NewToolCall("t1", "shell", `{"cmd":"ls"}`, enum.TooltypeDelegated)
	if err != nil {
		t.Fatal(err)
	}
	call.SetOutput("OUTPUT-BYTES")
	if err := reply.AddToolCall(call); err != nil {
		t.Fatal(err)
	}
	c.Append(reply)

	window := c.ReplayWindow()
	if len(window) != 2 {
		t.Fatalf("window = %d messages, want 2", len(window))
	}
	got := window[1]
	if len(got.ToolCalls()) != 1 || got.ToolCalls()[0].Output() != "OUTPUT-BYTES" {
		t.Fatalf("window tool calls = %+v, want the delegated call with its output", got.ToolCalls())
	}
	if strings.Contains(got.Content(), "OUTPUT-BYTES") || strings.Contains(got.Content(), "[agent tool:") || strings.Contains(got.Content(), "[written by the agent") {
		t.Fatalf("window content was folded: %q", got.Content())
	}
	// The model fold still applies on top of the same window.
	model := c.ModelReplay()[1]
	if len(model.ToolCalls()) != 0 || !strings.Contains(model.Content(), "OUTPUT-BYTES") || !strings.Contains(model.Content(), "[agent tool: shell]") {
		t.Fatalf("model replay = %d calls, content %q", len(model.ToolCalls()), model.Content())
	}
}

func TestOrdinaryRoomReplayUnchangedByWatchRule(t *testing.T) {
	c := mustConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	c.Append(m)
	a, _ := entity.NewMessage(enum.RoleAssistant, "hello")
	c.Append(a)
	if got := len(c.ModelReplay()); got != 2 {
		t.Fatalf("ordinary room replay = %d messages, want both", got)
	}
}

// The emptiness a first binding answers: every pick that can bind a room
// clears it, and a fusion-only room is already bound.
func TestUnboundReadsTheWholeBinding(t *testing.T) {
	fresh, _ := NewConversation("")
	if !fresh.Unbound() {
		t.Fatal("a fresh room reports bound")
	}
	fusion, _ := NewConversation("")
	if err := fusion.SetFusion("fusion_x"); err != nil {
		t.Fatal(err)
	}
	agent, _ := NewConversation("")
	if err := agent.BindAgent("claude"); err != nil {
		t.Fatal(err)
	}
	provider, _ := NewConversation("")
	provider.SetProviderID("prov")
	provider.SetModelID("m1")
	studio, _ := NewConversation("")
	if err := studio.SetStudio(enum.ModelTypeImage); err != nil {
		t.Fatal(err)
	}
	for _, c := range []*Conversation{agent, provider, studio, fusion} {
		if c.Unbound() {
			t.Fatalf("a bound room reports unbound: agent=%q provider=%q model=%q studio=%q fusion=%q",
				c.AgentID(), c.ProviderID(), c.ModelID(), c.Studio(), c.FusionID())
		}
	}
}

// A room that never picked a runtime can take another room's whole binding; one
// that has its own keeps it, and the two are independent afterwards.
func TestAdoptBindingTakesTheWholeBindingOnce(t *testing.T) {
	provider, _ := NewConversation("")
	provider.SetProviderID("prov")
	provider.SetModelID("m1")
	provider.SetEffort(enum.EffortHigh)
	provider.SetUpstream("east")
	agent, _ := NewConversation("")
	if err := agent.BindAgent("claude"); err != nil {
		t.Fatal(err)
	}
	agent.SetModelID("sonnet")
	if err := agent.SetAgentOption("mode", "plan"); err != nil {
		t.Fatal(err)
	}
	fusion, _ := NewConversation("")
	fusion.SetProviderID("lead")
	fusion.SetModelID("m2")
	if err := fusion.SetFusion("fusion_x"); err != nil {
		t.Fatal(err)
	}
	for name, src := range map[string]*Conversation{"provider": provider, "agent": agent, "fusion": fusion} {
		c, _ := NewConversation("")
		if err := c.SetWatchOf("c_boss"); err != nil {
			t.Fatal(err)
		}
		if err := c.AdoptBinding(*src); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if c.ProviderID() != src.ProviderID() || c.ModelID() != src.ModelID() || c.AgentID() != src.AgentID() || c.FusionID() != src.FusionID() ||
			c.Effort() != src.Effort() || c.Upstream() != src.Upstream() || !slices.Equal(c.AgentOptions(), src.AgentOptions()) {
			t.Fatalf("%s: the room took only part of the binding", name)
		}
		other, _ := NewConversation("")
		other.SetProviderID("other")
		other.SetModelID("m9")
		if err := c.AdoptBinding(*other); !errors.Is(err, ErrRoomBound) {
			t.Fatalf("%s: a bound room took another binding: %v", name, err)
		}
	}
	empty, _ := NewConversation("")
	c, _ := NewConversation("")
	if err := c.AdoptBinding(*empty); err != nil || !c.Unbound() {
		t.Fatalf("adopting nothing = %v, unbound %v", err, c.Unbound())
	}
}

// The committed head is the frozen prefix the model sees: CommitHead
// records it with the digest of each section already announced, and the
// aggregate owns its copies — neither the caller's map nor a getter's
// result may alias the stored state.
func TestConversationCommitHead(t *testing.T) {
	c := mustConv(t)
	if c.HeadCommitted() || c.Head() != "" || c.Announced() != nil {
		t.Fatal("a fresh room must not report a committed head")
	}
	digests := map[string]string{"skills": "d1", "workspace": "d2"}
	c.CommitHead("HEAD TEXT", digests)
	if !c.HeadCommitted() || c.Head() != "HEAD TEXT" {
		t.Fatalf("head = %q committed=%v", c.Head(), c.HeadCommitted())
	}
	if got := c.Announced(); len(got) != 2 || got["skills"] != "d1" || got["workspace"] != "d2" {
		t.Fatalf("announced = %v", got)
	}
	// The aggregate copied the digests: mutating the caller's map changes
	// nothing it stored.
	digests["skills"] = "tampered"
	if got := c.Announced()["skills"]; got != "d1" {
		t.Fatal("CommitHead aliased the caller's digests map")
	}
	// Announce advances one section only.
	c.Announce("skills", "d1b")
	if got := c.Announced(); got["skills"] != "d1b" || got["workspace"] != "d2" {
		t.Fatalf("announced after Announce = %v", got)
	}
	// The getter hands out a copy too.
	got := c.Announced()
	got["skills"] = "tampered"
	if c.Announced()["skills"] != "d1b" {
		t.Fatal("Announced aliased the aggregate's map")
	}
}

// A fold or a cleared history discards the committed head and its
// announced digests: the next turn rebuilds the head from current state.
func TestConversationHeadReset(t *testing.T) {
	c := mustConv(t)
	c.CommitHead("HEAD", map[string]string{"skills": "d1"})
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	c.Append(m)
	sum, _ := entity.NewMessage(enum.RoleUser, "SUMMARY")
	sum.SetUserType(enum.LLMUserTypeSystem)
	c.Compact(sum, 0, c.Messages())
	if c.HeadCommitted() || c.Head() != "" || len(c.Announced()) != 0 {
		t.Fatal("Compact kept the committed head")
	}

	c.CommitHead("HEAD 2", map[string]string{"skills": "d2"})
	c.ClearHistory()
	if c.HeadCommitted() || c.Head() != "" || len(c.Announced()) != 0 {
		t.Fatal("ClearHistory kept the committed head")
	}
}

// A fork carries the committed head and its announced digests — copied,
// not aliased, so announcing on the copy never reaches the source.
func TestConversationForkCopiesHead(t *testing.T) {
	c := mustConv(t)
	c.CommitHead("HEAD", map[string]string{"skills": "d1"})
	fork, err := c.Fork()
	if err != nil {
		t.Fatal(err)
	}
	if !fork.HeadCommitted() || fork.Head() != "HEAD" || fork.Announced()["skills"] != "d1" {
		t.Fatalf("fork head = %q announced=%v", fork.Head(), fork.Announced())
	}
	fork.Announce("skills", "d2")
	if c.Announced()["skills"] != "d1" {
		t.Fatal("the fork shared its announced map with the source")
	}
}

// A sandboxed room's mark is set once at creation and never comes off
// (#395): every room kind the sandbox does not cover refuses it, and a
// marked room refuses the moves that would take it off the runtime,
// fusion, or project its confinement was bound to. Fork copies the mark
// with the history.
func TestConversationSandboxed(t *testing.T) {
	// Each room kind refuses the mark.
	for name, mark := range map[string]func(*Conversation) error{
		"studio":   func(c *Conversation) error { return c.SetStudio(enum.ModelTypeImage) },
		"sidekick": func(c *Conversation) error { return c.SetSideOf(enum.RoomSidekick, "c_lead") },
		"critic":   func(c *Conversation) error { return c.SetSideOf(enum.RoomCritic, "c_lead") },
		"watch":    func(c *Conversation) error { return c.SetWatchOf("c_resident") },
		"resident": func(c *Conversation) error { c.SetResident(true); return nil },
		"fusion":   func(c *Conversation) error { return c.SetFusion("fusion_x") },
		"agent":    func(c *Conversation) error { return c.BindAgent("claude") },
	} {
		t.Run(name, func(t *testing.T) {
			c := mustConv(t)
			if err := mark(c); err != nil {
				t.Fatalf("mark %s: %v", name, err)
			}
			if err := c.SetSandboxed(); err == nil {
				t.Fatalf("SetSandboxed accepted a %s room", name)
			}
			if c.Marks().Sandboxed {
				t.Fatal("a refused mark still landed")
			}
		})
	}

	c := mustConv(t)
	if c.Marks().Sandboxed {
		t.Fatal("a fresh room must not be sandboxed")
	}
	if err := c.SetSandboxed(); err != nil {
		t.Fatal(err)
	}
	if !c.Marks().Sandboxed {
		t.Fatal("SetSandboxed did not mark the room")
	}
	if err := c.SetSandboxed(); err != nil {
		t.Fatalf("re-marking must be a no-op: %v", err)
	}

	// The moves that would take the room off its confinement refuse.
	if err := c.BindAgent("claude"); !errors.Is(err, ErrRoomSandboxed) {
		t.Fatalf("BindAgent on a marked room = %v, want ErrRoomSandboxed", err)
	}
	if err := c.SetFusion("fusion_x"); !errors.Is(err, ErrRoomSandboxed) {
		t.Fatalf("SetFusion on a marked room = %v, want ErrRoomSandboxed", err)
	}
	if err := c.SetProject("p_other"); !errors.Is(err, ErrRoomSandboxed) {
		t.Fatalf("SetProject on a marked room = %v, want ErrRoomSandboxed", err)
	}
	// A side role on a marked room is a second job: refused for every side
	// role, and the sandbox mark stays exactly as it was.
	for _, role := range enum.SideRoles() {
		if err := c.SetSideOf(role, "c_lead"); !errors.Is(err, ErrRoomHasRole) {
			t.Fatalf("SetSideOf(%s) on a marked room = %v, want ErrRoomHasRole", role, err)
		}
	}
	if !c.Marks().Sandboxed || c.Role() != enum.RoomOwner {
		t.Fatalf("marks after refused sides = %+v", c.Marks())
	}

	// Re-asserting the same project is not a move.
	if err := c.SetProject(c.ProjectID()); err != nil {
		t.Fatalf("SetProject with the same id = %v", err)
	}
	// Clearing a fusion the room cannot have is still allowed — the
	// refusal is on binding one, not on the empty write.
	if err := c.SetFusion(""); err != nil {
		t.Fatalf("SetFusion(\"\") = %v", err)
	}

	// The mark copies with the history.
	fork, err := c.Fork()
	if err != nil {
		t.Fatal(err)
	}
	if !fork.Marks().Sandboxed {
		t.Fatal("a fork of a marked room must carry the mark")
	}
}

// Rooms NusaShell runs for itself stay on this machine, whichever of the
// two marks lands first.
func TestSandboxedAndBuildRoomsStayLocal(t *testing.T) {
	sandboxed, _ := NewConversation("c_sandbox")
	if err := sandboxed.SetSandboxed(); err != nil {
		t.Fatal(err)
	}
	if err := sandboxed.SetEnvironment(enum.EnvironmentSSH, "ssh_1"); !errors.Is(err, ErrRoomNeedsLocal) {
		t.Fatalf("moving a sandboxed room = %v", err)
	}
	remote, _ := NewConversation("c_remote")
	if err := remote.SetEnvironment(enum.EnvironmentSSH, "ssh_1"); err != nil {
		t.Fatal(err)
	}
	if err := remote.SetSandboxed(); !errors.Is(err, ErrRoomNeedsLocal) {
		t.Fatalf("sandboxing a remote room = %v", err)
	}
}

// A project is a set of folders on this machine, so its room cannot move
// to another environment — and the refusal leaves the binding untouched.
func TestProjectRoomStaysOnThisMachine(t *testing.T) {
	c := mustConv(t)
	if err := c.SetProject("p_1"); err != nil {
		t.Fatal(err)
	}
	c.SetWorkspace("/rooms/a")
	err := c.SetEnvironment(enum.EnvironmentSSH, "ssh_1")
	if !errors.Is(err, ErrProjectNeedsLocal) {
		t.Fatalf("moving a project room = %v, want ErrProjectNeedsLocal", err)
	}
	if c.Environment() != enum.EnvironmentLocal || c.EnvironmentTargetID() != "" ||
		c.Workspace() != "/rooms/a" || c.ProjectID() != "p_1" {
		t.Fatalf("refused move mutated the room: env %q target %q workspace %q project %q",
			c.Environment(), c.EnvironmentTargetID(), c.Workspace(), c.ProjectID())
	}
}

// The same rule read the other way: a room on another machine cannot join
// a project, and clearing one it never had stays free.
func TestRemoteRoomCannotJoinAProject(t *testing.T) {
	c := mustConv(t)
	if err := c.SetEnvironment(enum.EnvironmentSSH, "ssh_1"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetProject("p_1"); !errors.Is(err, ErrProjectNeedsLocal) {
		t.Fatalf("project on an ssh room = %v, want ErrProjectNeedsLocal", err)
	}
	if c.ProjectID() != "" {
		t.Fatalf("project = %q, want empty", c.ProjectID())
	}
	if err := c.SetProject(""); err != nil {
		t.Fatalf("SetProject(\"\") = %v, want nil", err)
	}
}

// RequestCopy is the room as one earlier call sent it: the first n
// messages and that call's tools, under the same prompt, filters, and
// briefs. A send on the copy — the keep-alive ping's whole point —
// appends and bills the copy alone; the room's history and usage never
// see it.
func TestRequestCopyIsolatesTheSend(t *testing.T) {
	c := mustConv(t)
	c.SetSystemPrompt("system prompt")
	c.SetMessageReplayFilter(func(m entity.Message) bool { return m.Content() != "hidden" })
	tools, err := valueobject.NewToolSchema("search", "d", nil, true, enum.ToolPermissionGeneral)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"keep", "hidden", "keep2", "keep3"} {
		role := enum.RoleUser
		if text == "keep3" {
			role = enum.RoleAssistant
		}
		m, err := entity.NewMessage(role, text)
		if err != nil {
			t.Fatal(err)
		}
		c.Append(m)
	}
	usage, err := valueobject.NewUsage(10, 4, 2, 3)
	if err != nil {
		t.Fatal(err)
	}
	c.AddUsage(usage)

	copy := c.RequestCopy(3, []valueobject.ToolSchema{tools})
	if got := len(copy.Messages()); got != 3 {
		t.Fatalf("copy messages = %d, want 3", got)
	}
	if got := copy.Tools(); len(got) != 1 || got[0].Name() != "search" {
		t.Fatalf("copy tools = %+v", got)
	}
	if copy.SystemPrompt() != "system prompt" {
		t.Fatalf("copy system prompt = %q", copy.SystemPrompt())
	}
	// The replay filter carried over: "hidden" is stored on the copy but
	// the model view drops it, exactly as on the room.
	if got := len(copy.ModelReplay()); got != 2 {
		t.Fatalf("copy ModelReplay = %d messages, want 2 (filter dropped one)", got)
	}

	// A send on the copy appends and bills the copy alone.
	reply, err := entity.NewMessage(enum.RoleAssistant, "ping")
	if err != nil {
		t.Fatal(err)
	}
	copy.Append(reply)
	pingUsage, err := valueobject.NewUsage(7, 6, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	copy.AddUsage(pingUsage)

	if got := len(c.Messages()); got != 4 {
		t.Fatalf("room messages = %d, want 4 — the copy's append leaked", got)
	}
	if got := c.Usage(); got != usage {
		t.Fatalf("room usage = %+v, want %+v — the copy's usage leaked", got, usage)
	}
	if got := len(copy.Messages()); got != 4 {
		t.Fatalf("copy messages after append = %d, want 4", got)
	}
}
