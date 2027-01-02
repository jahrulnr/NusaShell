package job

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoupload "github.com/jahrulnr/nusashell/infrastructure/repository/upload"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	toolfile "github.com/jahrulnr/nusashell/infrastructure/service/tool/file"
)

// scriptedToolCall is scriptedTurn with a real input payload: the first
// provider call asks for one named tool call, the second answers plainly.
type scriptedToolCall struct {
	calls int
	name  string
	input string
}

func (s *scriptedToolCall) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	s.calls++
	if s.calls == 1 {
		m, err := entity.NewMessage(enum.RoleAssistant, "calling "+s.name)
		if err != nil {
			return tr, err
		}
		call, err := entity.NewToolCall("call_1", s.name, s.input, enum.TooltypeOrigin)
		if err != nil {
			return tr, err
		}
		if err := m.AddToolCall(call); err != nil {
			return tr, err
		}
		m.SetFinishReason(enum.FinishReasonToolCalls)
		tr.Message = &m
		return tr, nil
	}
	m, _ := entity.NewMessage(enum.RoleAssistant, "done")
	m.SetFinishReason(enum.FinishReasonStop)
	tr.Message = &m
	return tr, nil
}

// attachmentJobDeps wires a channel-capable Deps whose local environment
// carries the real file tools, the real conversation repository, and the
// given upload store — the whole #556 path end to end. atts ride an
// earlier user message so the room's live history references them.
func attachmentJobDeps(t *testing.T, svc dservice.TextModelService, rules valueobject.AccessRules, dir string, uploads drepo.Uploads, atts ...valueobject.Attachment) Deps {
	t.Helper()
	d := hydrationDeps(t, svc)
	bundle := d.Environments[enum.EnvironmentLocal].(EnvironmentBundle)
	bundle.Tools = map[string]dservice.Tool{}
	bundle.DefaultRoot = dir
	ws := repoworkspace.NewLocal()
	readTool, err := toolfile.NewFileReadTool(ws, dir, toolfile.MediaDeps{})
	if err != nil {
		t.Fatal(err)
	}
	mediaTool, err := toolfile.NewReadMediaTool(ws, dir, toolfile.MediaDeps{})
	if err != nil {
		t.Fatal(err)
	}
	bundle.Tools["read_file"] = readTool
	bundle.Tools["read_media"] = mediaTool
	d.Environments[enum.EnvironmentLocal] = bundle
	d.Contacts = &fakeContactAccess{adm: admittedContact(rules)}
	d.Uploads = uploads
	conv := seedRoom(t, d.Convs, "room", "hi")
	if len(atts) > 0 {
		user, err := entity.NewMessage(enum.RoleUser, "earlier upload")
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range atts {
			user.AddAttachment(a)
		}
		conv.Append(user)
		if err := d.Convs.Save(t.Context(), conv); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Convs.AppendMessage(t.Context(), "room", user); err != nil {
			t.Fatal(err)
		}
	}
	conv.SetWorkspace(dir)
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	return d
}

// recordedOutput answers the recorded output of the first call named name.
func recordedOutput(t *testing.T, d Deps, name string) string {
	t.Helper()
	conv, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range conv.Messages() {
		for _, tc := range m.ToolCalls() {
			if tc.Name() == name {
				return tc.Output()
			}
		}
	}
	t.Fatalf("no %s call recorded", name)
	return ""
}

func saveUpload(t *testing.T, store *repoupload.Store, name, mediaType string, data []byte) valueobject.Attachment {
	t.Helper()
	_, att, err := store.Save(t.Context(), name, mediaType, data)
	if err != nil {
		t.Fatal(err)
	}
	return att
}

// A channel turn whose grant allows workspace reads reads the room's own
// upload through read_file: the bytes come from the pinned store, not the
// filesystem — the upload's directory is outside the room's workspace.
func TestChannelTurnReadsRoomAttachmentText(t *testing.T) {
	dir := t.TempDir()
	store, err := repoupload.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	att := saveUpload(t, store, "notes.txt", "text/plain", []byte("secret room notes"))
	svc := &scriptedToolCall{name: "read_file", input: `{"path":"` + att.URI() + `"}`}
	d := attachmentJobDeps(t, svc, contactRules(dir), dir, store, att)

	if err := send(t, d, nil, channelOpts()); err != nil {
		t.Fatal(err)
	}
	if out := recordedOutput(t, d, "read_file"); !strings.Contains(out, "secret room notes") {
		t.Fatalf("read_file output = %q, want the upload's bytes", out)
	}
}

// read_media takes the same road for an image: the vision-capable-free
// model gets the file attached from the verified bytes.
func TestChannelTurnReadsRoomAttachmentImage(t *testing.T) {
	dir := t.TempDir()
	store, err := repoupload.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	image, err := os.ReadFile("../../test/media/image.png")
	if err != nil {
		t.Fatal(err)
	}
	att := saveUpload(t, store, "photo.png", "image/png", image)
	svc := &scriptedToolCall{name: "read_media", input: `{"path":"` + att.URI() + `"}`}
	d := attachmentJobDeps(t, svc, contactRules(dir), dir, store, att)

	if err := send(t, d, nil, channelOpts()); err != nil {
		t.Fatal(err)
	}
	if out := recordedOutput(t, d, "read_media"); !strings.Contains(out, "loaded image") {
		t.Fatalf("read_media output = %q, want the attachment receipt", out)
	}
}

// The exception authorizes only what this room's history references: an
// upload that exists in the store but belongs to no message here, an
// arbitrary path, and a nested spelling of the stored name all fall back
// to the confined denial.
func TestChannelTurnAttachmentDenials(t *testing.T) {
	dir := t.TempDir()
	store, err := repoupload.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	att := saveUpload(t, store, "notes.txt", "text/plain", []byte("someone else's notes"))
	nested := strings.Replace(att.URI(), "/"+filepath.Base(att.URI()), "/sub/"+filepath.Base(att.URI()), 1)
	for name, input := range map[string]string{
		// The upload exists and StoredRef resolves it, but this room's
		// history never names it — another room's attachment.
		"unreferenced upload": `{"path":"` + att.URI() + `"}`,
		"arbitrary path":      `{"path":"/etc/hostname"}`,
		"nested basename":     `{"path":"` + nested + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			svc := &scriptedToolCall{name: "read_file", input: input}
			// No attachment on the room's messages: every case must deny.
			d := attachmentJobDeps(t, svc, contactRules(dir), dir, store)
			if err := send(t, d, nil, channelOpts()); err != nil {
				t.Fatal(err)
			}
			out := recordedOutput(t, d, "read_file")
			if !strings.Contains(out, "outside this room's workspace") {
				t.Fatalf("%s: read_file output = %q, want the confined denial", name, out)
			}
			if strings.Contains(out, "someone else's notes") {
				t.Fatalf("%s: denial leaked the upload's bytes", name)
			}
		})
	}
}

// Without the read grant the tool gate refuses the call before the
// reader matters — and the replay filter keeps a prior granted read's
// record out of this contact's view.
func TestChannelTurnWithoutReadGrant(t *testing.T) {
	dir := t.TempDir()
	store, err := repoupload.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	att := saveUpload(t, store, "notes.txt", "text/plain", []byte("secret room notes"))
	svc := &scriptedToolCall{name: "read_file", input: `{"path":"` + att.URI() + `"}`}
	rules := contactRules(dir)
	rules.Tools = []valueobject.AccessCategory{valueobject.AccessWriteWorkspace}
	d := attachmentJobDeps(t, svc, rules, dir, store, att)

	if err := send(t, d, nil, channelOpts()); err != nil {
		t.Fatal(err)
	}
	if out := recordedOutput(t, d, "read_file"); !strings.Contains(out, "tool not permitted") {
		t.Fatalf("read_file output = %q, want the gate refusal", out)
	}
}

// An upload store that cannot verify pinned bytes never serves the
// exception, even for a referenced attachment.
func TestChannelTurnPlainUploadsStoreDenies(t *testing.T) {
	dir := t.TempDir()
	store, err := repoupload.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	att := saveUpload(t, store, "notes.txt", "text/plain", []byte("secret room notes"))
	svc := &scriptedToolCall{name: "read_file", input: `{"path":"` + att.URI() + `"}`}
	d := attachmentJobDeps(t, svc, contactRules(dir), dir, struct{ drepo.Uploads }{}, att)

	if err := send(t, d, nil, channelOpts()); err != nil {
		t.Fatal(err)
	}
	if out := recordedOutput(t, d, "read_file"); !strings.Contains(out, "outside this room's workspace") {
		t.Fatalf("read_file output = %q, want the confined denial", out)
	}
}

// loadAtSpy counts history reads and answers a scripted sealed tail, so a
// reader test can prove when the live scan sufficed and what LoadAt saw.
type loadAtSpy struct {
	drepo.Conversation
	calls int
	msgs  []entity.Message
	err   error
}

func (s *loadAtSpy) LoadAt(context.Context, string, int, int) ([]entity.Message, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	return s.msgs, nil
}

// pinnedSpy counts verifications so a test can prove the store was never
// asked to open an unmatched path's metadata.
type pinnedSpy struct {
	drepo.PinnedUploadReader
	calls int
}

func (s *pinnedSpy) ReadPinnedUpload(ctx context.Context, att valueobject.Attachment) ([]byte, error) {
	s.calls++
	return s.PinnedUploadReader.ReadPinnedUpload(ctx, att)
}

// roomReader builds the reader over a live aggregate and a spy history.
func roomReader(conv *aggregate.Conversation, convs drepo.Conversation, pinned drepo.PinnedUploadReader) *roomAttachmentReader {
	return &roomAttachmentReader{convs: convs, pinned: pinned, convID: conv.ID(), conv: conv}
}

func liveRoom(t *testing.T, msgs ...entity.Message) *aggregate.Conversation {
	t.Helper()
	conv, err := aggregate.NewConversation("room")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		conv.Append(m)
	}
	return conv
}

func userMessage(t *testing.T, text string, atts ...valueobject.Attachment) entity.Message {
	t.Helper()
	m, err := entity.NewMessage(enum.RoleUser, text)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range atts {
		m.AddAttachment(a)
	}
	return m
}

// A live-tail match serves the pinned bytes without ever reading history.
func TestRoomReaderLiveMatchSkipsHistory(t *testing.T) {
	store, err := repoupload.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	att := saveUpload(t, store, "notes.txt", "text/plain", []byte("live notes"))
	conv := liveRoom(t, userMessage(t, "hi", att))
	spy := &loadAtSpy{}
	r := roomReader(conv, spy, store)

	data, uri, ok, err := r.ReadRoomAttachment(t.Context(), strings.TrimPrefix(att.URI(), "file://"))
	if err != nil || !ok {
		t.Fatalf("read = ok=%v err=%v", ok, err)
	}
	if string(data) != "live notes" || uri != att.URI() {
		t.Fatalf("read = %q %q", data, uri)
	}
	if spy.calls != 0 {
		t.Fatalf("LoadAt called %d times on a live match", spy.calls)
	}
}

// Without a stored-reference preflight every non-live match reads history
// once: an arbitrary path and an unreferenced upload each cost one LoadAt
// and still answer no-match.
func TestRoomReaderHistoryMissReadsOnce(t *testing.T) {
	store, err := repoupload.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	att := saveUpload(t, store, "notes.txt", "text/plain", []byte("live notes"))
	conv := liveRoom(t, userMessage(t, "hi"))
	spy := &loadAtSpy{}
	r := roomReader(conv, spy, store)

	if _, _, ok, err := r.ReadRoomAttachment(t.Context(), "/etc/hostname"); err != nil || ok {
		t.Fatalf("arbitrary path = ok=%v err=%v, want no-match", ok, err)
	}
	if spy.calls != 1 {
		t.Fatalf("LoadAt called %d times for an arbitrary path, want 1", spy.calls)
	}
	if _, _, ok, err := r.ReadRoomAttachment(t.Context(), strings.TrimPrefix(att.URI(), "file://")); err != nil || ok {
		t.Fatalf("unreferenced upload = ok=%v err=%v, want no-match", ok, err)
	}
	if spy.calls != 2 {
		t.Fatalf("LoadAt called %d times, want 2 after both misses", spy.calls)
	}
}

// A path shaped like an upload this room never referenced must not cause
// the store to open anything: malformed metadata and a linked metadata
// file are foreign content, and reading either would leak an error or
// follow a link the room has no claim to. No-match is the ordinary
// outside-workspace denial downstream.
func TestRoomReaderForeignUploadNeverOpened(t *testing.T) {
	root := t.TempDir()
	store, err := repoupload.New(root)
	if err != nil {
		t.Fatal(err)
	}
	conv := liveRoom(t, userMessage(t, "hi"))

	foreign := filepath.Join(root, "u_foreign001")
	if err := os.MkdirAll(foreign, 0o700); err != nil {
		t.Fatal(err)
	}
	payload := filepath.Join(foreign, "payload.txt")
	if err := os.WriteFile(payload, []byte("foreign bytes"), 0o600); err != nil {
		t.Fatal(err)
	}

	for name, meta := range map[string][]byte{
		"malformed metadata": []byte("{not json"),
		"binary metadata":    []byte{0, 1, 2, 3},
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(foreign, "meta.json"), meta, 0o600); err != nil {
				t.Fatal(err)
			}
			pinned := &pinnedSpy{PinnedUploadReader: store}
			r := roomReader(conv, &loadAtSpy{}, pinned)
			if _, _, ok, err := r.ReadRoomAttachment(t.Context(), payload); err != nil || ok {
				t.Fatalf("foreign upload = ok=%v err=%v, want a clean no-match", ok, err)
			}
			if pinned.calls != 0 {
				t.Fatalf("ReadPinnedUpload ran %d times for an unreferenced path", pinned.calls)
			}
		})
	}

	// A metadata symlink is the same story: the room named nothing, so
	// the link is never followed.
	metaPath := filepath.Join(foreign, "meta.json")
	if err := os.Remove(metaPath); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.json")
	if err := os.WriteFile(outside, []byte(`{"sha256":"`+strings.Repeat("0", 64)+`","file":"payload.txt"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, metaPath); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	pinned := &pinnedSpy{PinnedUploadReader: store}
	r := roomReader(conv, &loadAtSpy{}, pinned)
	if _, _, ok, err := r.ReadRoomAttachment(t.Context(), payload); err != nil || ok {
		t.Fatalf("symlinked metadata = ok=%v err=%v, want a clean no-match", ok, err)
	}
	if pinned.calls != 0 {
		t.Fatalf("ReadPinnedUpload ran %d times for an unreferenced path", pinned.calls)
	}
}

// Sealed history counts: an attachment only an older, non-live message
// names is still the room's own.
func TestRoomReaderSealedHistoryMatch(t *testing.T) {
	store, err := repoupload.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	att := saveUpload(t, store, "old.png", "image/png", []byte("old bytes"))
	old, err := entity.NewMessage(enum.RoleUser, "earlier")
	if err != nil {
		t.Fatal(err)
	}
	old.AddAttachment(att)
	conv := liveRoom(t, userMessage(t, "hi"))
	spy := &loadAtSpy{msgs: []entity.Message{old}}
	r := roomReader(conv, spy, store)

	data, _, ok, err := r.ReadRoomAttachment(t.Context(), strings.TrimPrefix(att.URI(), "file://"))
	if err != nil || !ok || string(data) != "old bytes" {
		t.Fatalf("sealed read = %q ok=%v err=%v", data, ok, err)
	}
}

// A steer part's uploads authorize exactly like a user message's
// attachments — the folded input is still the room's own.
func TestRoomReaderSteerAttachmentMatch(t *testing.T) {
	store, err := repoupload.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	att := saveUpload(t, store, "steer.txt", "text/plain", []byte("steered"))
	assistant, err := entity.NewMessage(enum.RoleAssistant, "working")
	if err != nil {
		t.Fatal(err)
	}
	assistant.SetParts([]entity.MessagePart{{Kind: entity.MessagePartSteer, Text: "look", SteerAttachments: []valueobject.Attachment{att}}})
	conv := liveRoom(t, userMessage(t, "hi"), assistant)
	spy := &loadAtSpy{}
	r := roomReader(conv, spy, store)

	data, _, ok, err := r.ReadRoomAttachment(t.Context(), strings.TrimPrefix(att.URI(), "file://"))
	if err != nil || !ok || string(data) != "steered" {
		t.Fatalf("steer read = %q ok=%v err=%v", data, ok, err)
	}
	if spy.calls != 0 {
		t.Fatalf("LoadAt called %d times on a live steer match", spy.calls)
	}
}

// An assistant message's own attachments and a tool call's output
// attachments are not room references: only user-message attachments and
// steer parts count.
func TestRoomReaderIgnoresNonUserReferences(t *testing.T) {
	store, err := repoupload.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	att := saveUpload(t, store, "agent.png", "image/png", []byte("agent made"))
	assistant, err := entity.NewMessage(enum.RoleAssistant, "here")
	if err != nil {
		t.Fatal(err)
	}
	assistant.AddAttachment(att)
	conv := liveRoom(t, userMessage(t, "hi"), assistant)
	spy := &loadAtSpy{}
	r := roomReader(conv, spy, store)

	if _, _, ok, err := r.ReadRoomAttachment(t.Context(), strings.TrimPrefix(att.URI(), "file://")); err != nil || ok {
		t.Fatalf("assistant attachment = ok=%v err=%v, want no-match", ok, err)
	}
}

// An old stored copy of an edited live message cannot resurrect a dropped
// reference: LoadAt rows sharing a live message's id are excluded.
func TestRoomReaderExcludesLiveIDs(t *testing.T) {
	store, err := repoupload.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	att := saveUpload(t, store, "notes.txt", "text/plain", []byte("removed"))
	live := userMessage(t, "hi") // the edit dropped the attachment
	conv := liveRoom(t, live)
	stale, err := entity.NewMessage(enum.RoleUser, "hi")
	if err != nil {
		t.Fatal(err)
	}
	stale.SetID(live.ID())
	stale.AddAttachment(att)
	spy := &loadAtSpy{msgs: []entity.Message{stale}}
	r := roomReader(conv, spy, store)

	if _, _, ok, err := r.ReadRoomAttachment(t.Context(), strings.TrimPrefix(att.URI(), "file://")); err != nil || ok {
		t.Fatalf("stale copy = ok=%v err=%v, want no-match", ok, err)
	}
}

// Storage failures propagate: a history read error, and a pinned-read
// digest failure on bytes changed after the metadata check.
func TestRoomReaderPropagatesStorageErrors(t *testing.T) {
	root := t.TempDir()
	store, err := repoupload.New(root)
	if err != nil {
		t.Fatal(err)
	}
	att := saveUpload(t, store, "notes.txt", "text/plain", []byte("original"))
	conv := liveRoom(t, userMessage(t, "hi", att))

	spy := &loadAtSpy{err: errors.New("history store gone")}
	r := roomReader(conv, spy, store)
	// Force the history path by asking about a second, unreferenced upload.
	other := saveUpload(t, store, "other.txt", "text/plain", []byte("other"))
	if _, _, _, err := r.ReadRoomAttachment(t.Context(), strings.TrimPrefix(other.URI(), "file://")); err == nil || !strings.Contains(err.Error(), "history store gone") {
		t.Fatalf("LoadAt error = %v, want it propagated", err)
	}

	// Tamper the stored payload after the save: StoredRef still resolves
	// (meta intact) and history still matches, so the digest check is
	// what must fail — as an error, not a silent no-match.
	payload := filepath.Join(root, idOfURI(t, att.URI()), "notes.txt")
	if err := os.WriteFile(payload, []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	r = roomReader(conv, &loadAtSpy{}, store)
	if _, _, ok, err := r.ReadRoomAttachment(t.Context(), strings.TrimPrefix(att.URI(), "file://")); err == nil || ok {
		t.Fatalf("tampered bytes = ok=%v err=%v, want the verification error", ok, err)
	}
}

func idOfURI(t *testing.T, uri string) string {
	t.Helper()
	path := strings.TrimPrefix(uri, "file://")
	return filepath.Base(filepath.Dir(path))
}

// The gate itself: only a turn carrying the verified channel
// authorization — the guard scope bindContactAccess bound for this room
// and channel, plus contact rules that allow workspace reads — gets the
// reader, whatever the job's origin label says. A web-origin resume of a
// channel turn carries the same bound context and qualifies the same.
func TestRoomAttachmentReaderGate(t *testing.T) {
	dir := t.TempDir()
	store, err := repoupload.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	convs := repoconversation.NewConversationRepository(t.TempDir())
	conv := liveRoom(t, userMessage(t, "hi"))
	conv.SetWorkspace(dir)
	d := Deps{Convs: convs, Uploads: store}

	scopedCtx := func(rules valueobject.AccessRules, convID, channel string) context.Context {
		source := valueobject.ChatSource{Channel: channel, Sender: "Ana"}
		return withGuardScope(
			dservice.WithContactAccess(dservice.WithWorkspaceDir(context.Background(), dir), rules),
			newGuardScope(convID, source, admittedContact(rules)))
	}
	readCtx := func() context.Context { return scopedCtx(contactRules(dir), conv.ID(), "telegram") }

	// The gate reads the bound context, never the job's origin label: an
	// initial channel send and a web-origin resume of a channel turn bind
	// the same guard scope + contact access through bindContactAccess, so
	// both qualify identically.
	if r := d.roomAttachmentReader(readCtx(), conv); r == nil {
		t.Fatal("a channel-authorized turn got no reader")
	}

	// Contact access without the guard scope is not a verified channel
	// authorization.
	noScope := dservice.WithContactAccess(dservice.WithWorkspaceDir(context.Background(), dir), contactRules(dir))
	if r := d.roomAttachmentReader(noScope, conv); r != nil {
		t.Fatal("contact access without a guard scope got a reader")
	}

	// A scope naming another room authorizes nothing here.
	if r := d.roomAttachmentReader(scopedCtx(contactRules(dir), "other-room", "telegram"), conv); r != nil {
		t.Fatal("a foreign room's scope got a reader")
	}

	// A scope with no channel is not a channel authorization.
	if r := d.roomAttachmentReader(scopedCtx(contactRules(dir), conv.ID(), ""), conv); r != nil {
		t.Fatal("a channel-less scope got a reader")
	}

	// An unrestricted grant already reaches every file: the exception
	// would only shadow the ordinary policy, so it stays unbound.
	unrestricted := valueobject.AccessRules{
		Tools: []valueobject.AccessCategory{
			valueobject.AccessReadWorkspace, valueobject.AccessWriteWorkspace, valueobject.AccessExec,
			valueobject.AccessNetwork, valueobject.AccessSendFiles, valueobject.AccessBrowser, valueobject.AccessMemory,
		},
		MCPServers: []string{"*"}, Folders: []string{"*"}, Projects: []string{"*"},
		Runtimes:    []enum.Runtime{enum.RuntimeHarness, enum.RuntimeAgent, enum.RuntimeStudio},
		MemoryScope: valueobject.MemoryScopeOwner,
	}
	if r := d.roomAttachmentReader(scopedCtx(unrestricted, conv.ID(), "telegram"), conv); r != nil {
		t.Fatal("an unrestricted grant got a reader")
	}

	// A bound sandbox scope never gets it.
	sandboxed := dservice.WithSandbox(readCtx(), dservice.SandboxScope{ReadWrite: []string{dir}})
	if r := d.roomAttachmentReader(sandboxed, conv); r != nil {
		t.Fatal("a sandboxed turn got a reader")
	}

	// No permitted workspace bound: the contact rules are there but the
	// turn's workspace dir is empty.
	noDir := withGuardScope(
		dservice.WithContactAccess(context.Background(), contactRules(dir)),
		newGuardScope(conv.ID(), valueobject.ChatSource{Channel: "telegram"}, admittedContact(contactRules(dir))))
	if r := d.roomAttachmentReader(noDir, conv); r != nil {
		t.Fatal("a turn with no workspace dir got a reader")
	}

	// No contact access bound at all — the automation shape.
	if r := d.roomAttachmentReader(context.Background(), conv); r != nil {
		t.Fatal("an unscoped context got a reader")
	}

	// No read grant: rules without AccessReadWorkspace bind nothing.
	noRead := contactRules(dir)
	noRead.Tools = []valueobject.AccessCategory{valueobject.AccessWriteWorkspace}
	if r := d.roomAttachmentReader(scopedCtx(noRead, conv.ID(), "telegram"), conv); r != nil {
		t.Fatal("a contact without the read grant got a reader")
	}

	// A non-local environment never gets host upload access.
	remote := liveRoom(t, userMessage(t, "hi"))
	remote.SetWorkspace(dir)
	if err := remote.SetEnvironment(enum.EnvironmentSSH, "ssh_1"); err != nil {
		t.Fatal(err)
	}
	if r := d.roomAttachmentReader(readCtx(), remote); r != nil {
		t.Fatal("a remote-environment channel turn got a reader")
	}

	// An upload store without the pinned reader serves nothing.
	plain := Deps{Convs: convs, Uploads: struct{ drepo.Uploads }{}}
	if r := plain.roomAttachmentReader(readCtx(), conv); r != nil {
		t.Fatal("a non-pinned upload store got a reader")
	}

	// No conversation repository means sealed history cannot be checked.
	noConvs := Deps{Uploads: store}
	if r := noConvs.roomAttachmentReader(readCtx(), conv); r != nil {
		t.Fatal("a deps without Convs got a reader")
	}
}

// The replay filter hides a prior read's records from a contact whose
// grant lost workspace reads, and shows them again under a grant that has
// it — the stored history itself never changes.
func TestContactReplayFilterHidesFileReads(t *testing.T) {
	dir := t.TempDir()
	read := testSchema(t, "read_file")
	media := testSchema(t, "read_media")
	ctxFor := func(rules valueobject.AccessRules) context.Context {
		return dservice.WithContactAccess(dservice.WithWorkspaceDir(context.Background(), dir), rules)
	}
	withRead := contactRules(dir)
	withoutRead := contactRules(dir)
	withoutRead.Tools = []valueobject.AccessCategory{valueobject.AccessWriteWorkspace}

	deny := contactReplayFilter(ctxFor(withoutRead), nil)
	for _, s := range []valueobject.ToolSchema{read, media, testSchema(t, "project_context")} {
		tc, err := entity.NewToolCall("c1", s.Name(), `{}`, enum.TooltypeOrigin)
		if err != nil {
			t.Fatal(err)
		}
		if deny != nil && deny(tc) {
			t.Fatalf("%s replayed to a contact without the read grant", s.Name())
		}
	}

	allow := contactReplayFilter(ctxFor(withRead), nil)
	for _, s := range []valueobject.ToolSchema{read, media} {
		tc, err := entity.NewToolCall("c1", s.Name(), `{}`, enum.TooltypeOrigin)
		if err != nil {
			t.Fatal(err)
		}
		if allow != nil && !allow(tc) {
			t.Fatalf("%s hidden from a contact with the read grant", s.Name())
		}
	}
}

// A compaction checkpoint summarizes the whole prior history — including
// reads its sender may no longer repeat — so the message replay filter
// hides it from a scoped contact without the read grant while the stored
// history keeps it, and shows it again under a grant that has reads.
func TestContactMessageFilterHidesCompaction(t *testing.T) {
	dir := t.TempDir()
	checkpoint, err := entity.NewMessage(enum.RoleUser, "earlier the file read_file returned held the phrase secret-file-contents")
	if err != nil {
		t.Fatal(err)
	}
	checkpoint.SetUserType(enum.LLMUserTypeCompaction)
	assistant, err := entity.NewMessage(enum.RoleAssistant, "noted")
	if err != nil {
		t.Fatal(err)
	}
	conv := liveRoom(t, userMessage(t, "hi"), checkpoint, assistant)

	withoutRead := contactRules(dir)
	withoutRead.Tools = []valueobject.AccessCategory{valueobject.AccessWriteWorkspace}
	withRead := contactRules(dir)
	unrestricted := valueobject.AccessRules{
		Tools: []valueobject.AccessCategory{
			valueobject.AccessReadWorkspace, valueobject.AccessWriteWorkspace, valueobject.AccessExec,
			valueobject.AccessNetwork, valueobject.AccessSendFiles, valueobject.AccessBrowser, valueobject.AccessMemory,
		},
		MCPServers: []string{"*"}, Folders: []string{"*"}, Projects: []string{"*"},
		Runtimes:    []enum.Runtime{enum.RuntimeHarness, enum.RuntimeAgent, enum.RuntimeStudio},
		MemoryScope: valueobject.MemoryScopeOwner,
	}
	ctxFor := func(rules valueobject.AccessRules) context.Context {
		return dservice.WithContactAccess(dservice.WithWorkspaceDir(context.Background(), dir), rules)
	}

	// The denied sender's replay window drops the checkpoint — and with
	// it the summarized read's text — while ordinary messages still flow.
	conv.SetMessageReplayFilter(contactMessageFilter(ctxFor(withoutRead)))
	window := conv.ReplayWindow()
	for _, m := range window {
		if strings.Contains(m.Content(), "secret-file-contents") {
			t.Fatalf("checkpoint content replayed to a contact without the read grant: %q", m.Content())
		}
	}
	if len(window) != 2 {
		t.Fatalf("replay window = %d messages, want the two non-checkpoint messages", len(window))
	}
	// Stored history is untouched: the checkpoint is still there.
	stored := false
	for _, m := range conv.Messages() {
		if m.UserType() == enum.LLMUserTypeCompaction {
			stored = true
		}
	}
	if !stored {
		t.Fatal("the stored history lost its compaction checkpoint")
	}

	// The permitted sender sees the same checkpoint replay.
	conv.SetMessageReplayFilter(contactMessageFilter(ctxFor(withRead)))
	window = conv.ReplayWindow()
	seen := false
	for _, m := range window {
		if m.UserType() == enum.LLMUserTypeCompaction {
			seen = true
		}
	}
	if !seen {
		t.Fatal("checkpoint hidden from a contact with the read grant")
	}

	// An unrestricted grant binds no filter at all.
	if contactMessageFilter(ctxFor(unrestricted)) != nil {
		t.Fatal("an unrestricted grant got a message filter")
	}
}
