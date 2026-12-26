package appcontrol

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"testing"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

type wakeRooms struct {
	infos map[string]drepo.ConversationInfo
}

func (r wakeRooms) List(context.Context) ([]drepo.ConversationInfo, error) {
	out := make([]drepo.ConversationInfo, 0, len(r.infos))
	for _, info := range r.infos {
		out = append(out, info)
	}
	return out, nil
}
func (r wakeRooms) Info(_ context.Context, id string) (drepo.ConversationInfo, error) {
	if info, ok := r.infos[id]; ok {
		return info, nil
	}
	return drepo.ConversationInfo{}, apperror.NewNotFoundError("conversation "+id, nil)
}
func (r wakeRooms) History(context.Context, string, int, int) ([]entity.Message, error) {
	return nil, nil
}
func (r wakeRooms) Workspace(context.Context, string) (string, error)     { return "", nil }
func (r wakeRooms) PendingApprovals(string) []valueobject.ApprovalRequest { return nil }
func (r wakeRooms) PendingElicitations(string) []valueobject.Elicitation  { return nil }
func (r wakeRooms) LiveActivity(string) []appjob.LiveToolCall             { return nil }
func (r wakeRooms) AnswerElicitation(string, string, valueobject.ElicitationAnswer) error {
	return nil
}
func (r wakeRooms) Annotate(context.Context, string, appconversation.Annotation) (bool, error) {
	return false, nil
}
func (r wakeRooms) OpenFile(context.Context, appconversation.Place, string) (io.ReadCloser, fs.FileInfo, string, error) {
	return nil, nil, "", fs.ErrNotExist
}
func (r wakeRooms) Environment(context.Context, string) (enum.Environment, error) {
	return enum.EnvironmentLocal, nil
}
func (r wakeRooms) Workers(_ context.Context, parentID string) ([]drepo.ConversationInfo, error) {
	var out []drepo.ConversationInfo
	for _, info := range r.infos {
		if info.WorkerOf == parentID {
			out = append(out, info)
		}
	}
	return out, nil
}
func (r wakeRooms) Continuing(string) bool { return false }
func (r wakeRooms) ContinuationOwed(drepo.ConversationInfo) bool {
	return false
}

type wakeQueue struct {
	calls  int
	convID string
	text   string
	origin valueobject.TurnOrigin
	event  valueobject.SystemEvent
	err    error
}

func (q *wakeQueue) Enqueue(_ context.Context, convID, _, _, text string, _ []valueobject.Attachment, opts appjob.SendOptions) (int, error) {
	q.calls++
	q.convID, q.text, q.origin = convID, text, opts.Origin
	if opts.Event != nil {
		q.event = *opts.Event
	}
	if q.err != nil {
		return 0, q.err
	}
	return 1, nil
}
func (q *wakeQueue) QueueDepth(string) int { return q.calls }

func (q *wakeQueue) QueueInput(ctx context.Context, convID, providerID, modelID, text string, attachments []valueobject.Attachment, opts appjob.SendOptions, inputID string) (int, bool, error) {
	position, err := q.Enqueue(ctx, convID, providerID, modelID, text, attachments, opts)
	return position, err == nil, err
}

func wakeStatus(err error) int {
	if err == nil {
		return 0
	}
	if ae, ok := errors.AsType[*apperror.AppError](err); ok {
		return ae.StatusCode()
	}
	return 0
}

func TestWakeDeliversBoardProvenance(t *testing.T) {
	rooms := wakeRooms{infos: map[string]drepo.ConversationInfo{"c_1": {ID: "c_1"}}}
	queue := &wakeQueue{}
	app := &App{rooms: rooms, turns: &fakeTurns{}, queue: queue}
	out, err := app.Wake(context.Background(), "c_1", "Board: tickets you watch changed.")
	if err != nil {
		t.Fatal(err)
	}
	if out.Delivery != "queued" {
		t.Fatalf("delivery = %q, want queued", out.Delivery)
	}
	if queue.calls != 1 || queue.convID != "c_1" || queue.text == "" || queue.origin.Kind != enum.TurnOriginBoard || queue.origin.Name != "" {
		t.Fatalf("queue call = %+v origin %+v", queue, queue.origin)
	}
	if queue.event.Source != valueobject.EventSourceBoard || queue.event.Severity != enum.EventRoutine || queue.event.Title == "" {
		t.Fatalf("wake event = %+v, want a routine board system event", queue.event)
	}
	if _, err := app.Wake(context.Background(), "missing", "x"); wakeStatus(err) != 404 {
		t.Fatalf("missing room status=%d err=%v", wakeStatus(err), err)
	}
	appNoQueue := &App{rooms: rooms, turns: &fakeTurns{}}
	if _, err := appNoQueue.Wake(context.Background(), "c_1", "x"); wakeStatus(err) != 503 {
		t.Fatalf("nil queue status=%d err=%v", wakeStatus(err), err)
	}
	queue.err = apperror.New(429, "conversation queue full", nil)
	out, err = app.Wake(context.Background(), "c_1", "x")
	if err != nil || out.Delivery != "skipped" || out.Reason != "full" {
		t.Fatalf("full queue = %+v, %v, want skipped/full with no error", out, err)
	}
}
