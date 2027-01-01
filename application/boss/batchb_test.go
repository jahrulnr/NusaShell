package appboss

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

func finishEventAt(t *testing.T, r *rig, key string, at time.Time, err error) {
	t.Helper()
	conv := r.rooms.convs[r.app.ConversationID()]
	line, _ := entity.NewUserMessage(valueobject.UserInput{Text: "body"})
	line.SetUserType(enum.LLMUserTypeEvent)
	line.SetEvent(valueobject.NewSystemEvent(key, "crash", enum.EventUrgent, "crash"))
	line.SetCreatedAt(at)
	conv.Append(line)
	ans, _ := entity.NewMessage(enum.RoleAssistant, valueobject.QuietReply)
	conv.Append(ans)
	r.app.TurnFinished(conv.ID(), "send", valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: "crash"}, true, err, eventFact(line, &ans))
	r.deliver()
}

func TestNotifyOwnerRoomGateLinksAndOff(t *testing.T) {
	r := newRig(t, link(t))
	count, err := r.app.NotifyOwner(context.Background(), r.app.ConversationID(), "hello owner", true)
	if err != nil || count != 1 {
		t.Fatalf("NotifyOwner = %d, %v; want one linked chat", count, err)
	}
	if got := r.app.Status().Deliveries; len(got) != 1 || got[0].ID == "" {
		t.Fatalf("deliveries = %+v", got)
	}
	if _, err = r.app.NotifyOwner(context.Background(), otherRoom(t, r), "hello", false); err == nil || err.Error() != "only NusaBoss can notify the owner's chats" {
		t.Fatalf("non-resident err = %v", err)
	}

	r = newRig(t)
	count, err = r.app.NotifyOwner(context.Background(), r.app.ConversationID(), "hello", false)
	if err != nil || count != 0 || len(r.app.Status().Deliveries) != 0 {
		t.Fatalf("no links = %d, %v deliveries %+v", count, err, r.app.Status().Deliveries)
	}

	r.cfg.Enabled = "off"
	if _, err = r.app.NotifyOwner(context.Background(), r.app.ConversationID(), "hello", false); apperror.As(err).StatusCode() != 409 || err.Error() != "NusaBoss is off" {
		t.Fatalf("off err = %v", err)
	}
}

// A heartbeat runs in the watch room, which has no chat of its own: its
// message goes to the chats linked to NusaBoss, and alerts as NusaBoss.
func TestNotifyOwnerFromAHeartbeatReachesNusaBossChats(t *testing.T) {
	r := newRig(t, link(t))
	r.links.room = r.app.ConversationID()
	count, err := r.app.NotifyOwner(context.Background(), r.app.WatchRoomID(), "a thread is stuck", false)
	if err != nil || count != 1 {
		t.Fatalf("NotifyOwner from the watch room = %d, %v; want one linked chat", count, err)
	}
	if got := r.app.Status().Deliveries; len(got) != 1 {
		t.Fatalf("deliveries = %+v", got)
	}
}

func TestOccurrenceResolvesAfterSuccessfulEventTurnOnly(t *testing.T) {
	r := newRig(t)
	start := *r.now
	r.app.note(valueobject.NewSystemEvent("crash.oom.nusashell", "crash", enum.EventUrgent, "OOM"))
	r.app.note(valueobject.NewSystemEvent("disk.data", "disk", enum.EventUrgent, "Disk full"))
	finishEventAt(t, r, "crash.oom.nusashell", start, errorsNew("boom"))
	if incident(r, "crash.oom.nusashell") == nil {
		t.Fatal("failed turn resolved the occurrence")
	}
	finishEventAt(t, r, "crash.oom.nusashell", start, nil)
	if incident(r, "crash.oom.nusashell") != nil {
		t.Fatal("successful turn kept the occurrence open")
	}
	if incident(r, "disk.data") == nil {
		t.Fatal("successful turn resolved an ongoing condition")
	}
}

func errorsNew(text string) error { return simpleError(text) }

type simpleError string

func (e simpleError) Error() string { return string(e) }

func TestSwitchingOffClearsStateAndMarkerAndOnRestartsIt(t *testing.T) {
	r := newRig(t, link(t))
	st := &memState{}
	withState(t, r, st, nil, time.Time{})
	r.app.note(valueobject.NewSystemEvent("disk.data", "disk", enum.EventUrgent, "Disk full"))
	if _, err := r.app.NotifyOwner(context.Background(), r.app.ConversationID(), "pending", false); err != nil {
		t.Fatal(err)
	}
	r.cfg.Enabled = "off"
	if r.app.Enabled() {
		t.Fatal("Enabled stayed on")
	}
	if got := r.app.Status(); len(got.Incidents) != 0 || len(got.Deliveries) != 0 || got.Enabled {
		t.Fatalf("off status = %+v", got)
	}
	if st.st.Run.Running || len(st.st.Incidents) != 0 || len(st.st.Deliveries) != 0 {
		t.Fatalf("saved off state = %+v", st.st)
	}
	r.cfg.Enabled = "on"
	if !r.app.Enabled() || !st.st.Run.Running || st.st.Run.PID == 0 {
		t.Fatalf("saved on marker = %+v enabled %v", st.st.Run, r.app.Enabled())
	}
}

func TestBootWhileOffSkipsUncleanAndClearsWaitingState(t *testing.T) {
	r := newRig(t, link(t))
	r.cfg.Enabled = "off"
	chat := link(t).Chat()
	st := &memState{st: drepo.BossState{
		Run:        drepo.BossRun{Running: true, PID: 99, StartedAt: (*r.now).Add(-time.Hour), AliveAt: (*r.now).Add(-time.Minute)},
		Incidents:  []drepo.BossIncident{{Key: "disk.data", Source: "disk", Severity: enum.EventUrgent, Title: "Disk", LastSeen: *r.now}},
		Deliveries: []*drepo.BossDelivery{{ID: "d1", MessageID: "m", Chat: chat, State: DeliveryPending, CreatedAt: *r.now, Text: "x"}},
	}}
	withState(t, r, st, nil, time.Time{})
	if r.app.unclean != nil || r.app.run.Running || len(r.app.Status().Incidents) != 0 || len(r.app.Status().Deliveries) != 0 {
		t.Fatalf("boot-off state unclean %+v run %+v status %+v", r.app.unclean, r.app.run, r.app.Status())
	}
}

func TestOffGatesEventInputsAndWatchers(t *testing.T) {
	r := newWatchRig(t)
	ctx := context.Background()
	if _, err := r.app.AddWatcher(ctx, WatcherInput{Name: new("api"), Check: new("tcp"), Target: new("127.0.0.1:9")}); err != nil {
		t.Fatal(err)
	}
	r.cfg.Enabled = "off"
	if _, err := r.app.Emit(ctx, valueobject.NewSystemEvent("x", "test", enum.EventUrgent, "x"), "body"); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("Emit off = %v", err)
	}
	if _, err := r.app.Heartbeat(ctx); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("Heartbeat off = %v", err)
	}
	r.app.runDueWatchers(ctx)
	if got := r.probe.count(); got != 0 {
		t.Fatalf("watcher ran %d times while off", got)
	}
	room := otherRoom(t, r.rig)
	for range threadFailingAfter {
		r.app.TurnFinished(room, "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, true, simpleError("boom"), valueobject.TurnFact{})
	}
	for range threadFailingAfter {
		r.app.AutomationRan("nightly", enum.RunFailed, "boom")
	}
	if len(r.app.Status().Incidents) != 0 {
		t.Fatalf("off incidents = %+v", r.app.Status().Incidents)
	}
}

func TestDismissDeliveryDropsOneRecord(t *testing.T) {
	r := newRig(t, link(t))
	if _, err := r.app.NotifyOwner(context.Background(), r.app.ConversationID(), "first", false); err != nil {
		t.Fatal(err)
	}
	d := r.app.Status().Deliveries[0]
	if err := r.app.DismissDelivery(context.Background(), d.ID); err != nil {
		t.Fatal(err)
	}
	if len(r.app.Status().Deliveries) != 0 {
		t.Fatalf("deliveries after dismiss = %+v", r.app.Status().Deliveries)
	}
	if err := r.app.DismissDelivery(context.Background(), d.ID); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("second dismiss = %v, want 404", err)
	}
}

// The wire shape of the status is what the web reads: a delivery carries its
// id as "id" — the field the dismiss chip sends back — and no view field
// leaks its Go name as a capitalised key.
func TestStatusDeliveriesCarryIDOnTheWire(t *testing.T) {
	r := newRig(t, link(t))
	if _, err := r.app.NotifyOwner(context.Background(), r.app.ConversationID(), "hello", false); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(r.app.Status())
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Deliveries []map[string]any `json:"deliveries"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	if len(wire.Deliveries) != 1 {
		t.Fatalf("deliveries on the wire = %s, want one record", raw)
	}
	rec := wire.Deliveries[0]
	id, _ := rec["id"].(string)
	if id == "" {
		t.Fatalf("delivery on the wire has no \"id\": %s", raw)
	}
	if _, leaked := rec["ID"]; leaked {
		t.Fatalf("delivery carries the Go field name as a key: %s", raw)
	}
	if err := r.app.DismissDelivery(context.Background(), id); err != nil {
		t.Fatalf("dismiss the id the wire carried (%q): %v", id, err)
	}
	if got := r.app.Status().Deliveries; len(got) != 0 {
		t.Fatalf("deliveries after dismiss = %+v", got)
	}
	var tree any
	if err := json.Unmarshal(raw, &tree); err != nil {
		t.Fatal(err)
	}
	if key := capitalisedKey(tree); key != "" {
		t.Fatalf("status payload carries a Go field name as a key: %q", key)
	}
}

// capitalisedKey reports the first object key in a JSON tree that starts with
// an upper-case letter — a view field that lost its json tag.
func capitalisedKey(v any) string {
	switch node := v.(type) {
	case map[string]any:
		for key, child := range node {
			if key != "" && unicode.IsUpper(rune(key[0])) {
				return key
			}
			if found := capitalisedKey(child); found != "" {
				return found
			}
		}
	case []any:
		for _, child := range node {
			if found := capitalisedKey(child); found != "" {
				return found
			}
		}
	}
	return ""
}

func TestNotifyOwnerInputLimit(t *testing.T) {
	r := newRig(t, link(t))
	if _, err := r.app.NotifyOwner(context.Background(), r.app.ConversationID(), strings.Repeat("x", 2001), false); err == nil {
		t.Fatal("2001 runes accepted")
	}
}
