package localmodel

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

type fakeProjects struct {
	drepo.Project
	on   map[string]bool
	list []aggregate.Project
	err  error
}

func (f fakeProjects) List(context.Context) ([]aggregate.Project, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.list, nil
}

func (f fakeProjects) Get(_ context.Context, id string) (*aggregate.Project, error) {
	p, err := aggregate.NewProject(id, id, []string{"/tmp/" + id}, time.Now())
	if err != nil {
		return nil, err
	}
	p.SetLocalModelsOnly(f.on[id])
	return p, nil
}

type fakeRooms struct {
	project  map[string]string
	notFound map[string]bool
	err      error
}

func (f fakeRooms) Info(_ context.Context, convID string) (drepo.ConversationInfo, error) {
	if f.err != nil {
		return drepo.ConversationInfo{}, f.err
	}
	if f.notFound[convID] {
		return drepo.ConversationInfo{}, apperror.NewNotFoundError("conversation "+convID, errors.New("meta.json: no such file"))
	}
	return drepo.ConversationInfo{ID: convID, ProjectID: f.project[convID]}, nil
}

type fakeForward struct {
	calls int
	ans   bool
	err   error
}

func (f *fakeForward) Forwards(context.Context, *aggregate.Provider, entity.Model) (bool, error) {
	f.calls++
	return f.ans, f.err
}

func (f *fakeForward) ForwardsEndpoint(context.Context, string, string) (bool, error) {
	f.calls++
	return f.ans, f.err
}

func switchedProject(t *testing.T, id string) aggregate.Project {
	t.Helper()
	p, err := aggregate.NewProject(id, id, []string{"/tmp/" + id}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	p.SetLocalModelsOnly(true)
	return *p
}

func cloudProvider(t *testing.T) *aggregate.Provider {
	t.Helper()
	p, err := aggregate.NewProvider("openai", "OpenAI", "https://api.openai.com/v1", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	return &p
}

func localProvider(t *testing.T) *aggregate.Provider {
	t.Helper()
	p, err := aggregate.NewProvider("ollama", "Ollama", "http://localhost:11434", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	return &p
}

func model(t *testing.T, id string) entity.Model {
	t.Helper()
	m, err := entity.NewModel(id)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestAdmitOffPathMakesNoProbe(t *testing.T) {
	// No project has the switch on: admit without touching the forwarder.
	fw := &fakeForward{}
	g := New(fakeProjects{}, fakeRooms{}, fw)
	if err := g.Admit(context.Background(), cloudProvider(t), model(t, "gpt-5")); err != nil {
		t.Fatalf("admit = %v", err)
	}
	if fw.calls != 0 {
		t.Fatalf("forwarder called %d times on the off path", fw.calls)
	}
}

func TestAdmitCloudProviderRefused(t *testing.T) {
	p := switchedProject(t, "proj1")
	g := New(fakeProjects{list: []aggregate.Project{p}, on: map[string]bool{"proj1": true}},
		fakeRooms{project: map[string]string{"c1": "proj1"}}, &fakeForward{})
	ctx := dservice.WithConversationID(context.Background(), "c1")
	err := g.Admit(ctx, cloudProvider(t), model(t, "gpt-5"))
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("err = %v, want refusal", err)
	}
	var r *Refusal
	if !errors.As(err, &r) || r.Kind != RefuseCloudProvider {
		t.Fatalf("kind = %v", r)
	}
	if apperror.As(err).StatusCode() != 409 || apperror.As(err).Code() != CodeLocalModelsOnly {
		t.Fatalf("status/code = %d/%s", apperror.As(err).StatusCode(), apperror.As(err).Code())
	}
}

func TestAdmitLocalModelProbesForwarding(t *testing.T) {
	p := switchedProject(t, "proj1")
	fw := &fakeForward{ans: true}
	g := New(fakeProjects{list: []aggregate.Project{p}, on: map[string]bool{"proj1": true}},
		fakeRooms{project: map[string]string{"c1": "proj1"}}, fw)
	ctx := dservice.WithConversationID(context.Background(), "c1")
	err := g.Admit(ctx, localProvider(t), model(t, "llama3.2"))
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("forwarding model admitted: %v", err)
	}
	var r *Refusal
	_ = errors.As(err, &r)
	if r.Kind != RefuseForwards {
		t.Fatalf("kind = %v", r.Kind)
	}
}

func TestAdmitLocalNonForwardingAdmits(t *testing.T) {
	p := switchedProject(t, "proj1")
	fw := &fakeForward{ans: false}
	g := New(fakeProjects{list: []aggregate.Project{p}, on: map[string]bool{"proj1": true}},
		fakeRooms{project: map[string]string{"c1": "proj1"}}, fw)
	ctx := dservice.WithConversationID(context.Background(), "c1")
	if err := g.Admit(ctx, localProvider(t), model(t, "llama3.2")); err != nil {
		t.Fatalf("admit = %v", err)
	}
	if fw.calls != 1 {
		t.Fatalf("forwarder calls = %d", fw.calls)
	}
}

func TestAdmitCloudModelTag(t *testing.T) {
	p := switchedProject(t, "proj1")
	fw := &fakeForward{}
	g := New(fakeProjects{list: []aggregate.Project{p}, on: map[string]bool{"proj1": true}},
		fakeRooms{project: map[string]string{"c1": "proj1"}}, fw)
	ctx := dservice.WithConversationID(context.Background(), "c1")
	err := g.Admit(ctx, localProvider(t), model(t, "qwen3:cloud"))
	if !errors.Is(err, ErrRefused) {
		t.Fatal("cloud-tagged model admitted")
	}
	var r *Refusal
	_ = errors.As(err, &r)
	if r.Kind != RefuseCloudModel {
		t.Fatalf("kind = %v", r.Kind)
	}
	if fw.calls != 0 {
		t.Fatal("a cloud-tagged model must not reach the probe")
	}
}

func TestAdmitUndeclaredRefused(t *testing.T) {
	p := switchedProject(t, "proj1")
	g := New(fakeProjects{list: []aggregate.Project{p}, on: map[string]bool{"proj1": true}},
		fakeRooms{}, &fakeForward{})
	// No room, no declaration: whose content is unknowable.
	err := g.Admit(context.Background(), localProvider(t), model(t, "m"))
	if !errors.Is(err, ErrRefused) {
		t.Fatal("undeclared content admitted")
	}
	var r *Refusal
	_ = errors.As(err, &r)
	if r.Kind != RefuseUndeclared {
		t.Fatalf("kind = %v", r.Kind)
	}
}

func TestAdmitDeclaredNoneAdmits(t *testing.T) {
	p := switchedProject(t, "proj1")
	g := New(fakeProjects{list: []aggregate.Project{p}, on: map[string]bool{"proj1": true}},
		fakeRooms{}, &fakeForward{})
	ctx := dservice.WithoutProjectContent(context.Background())
	if err := g.Admit(ctx, cloudProvider(t), model(t, "gpt-5")); err != nil {
		t.Fatalf("declared-none content refused: %v", err)
	}
}

func TestAdmitUnreadableStateRefused(t *testing.T) {
	p := switchedProject(t, "proj1")
	g := New(fakeProjects{list: []aggregate.Project{p}, on: map[string]bool{"proj1": true}, err: errors.New("db down")},
		fakeRooms{}, &fakeForward{})
	if err := g.Admit(context.Background(), localProvider(t), model(t, "m")); !errors.Is(err, ErrRefused) {
		t.Fatal("unreadable project state admitted")
	}
}

func TestAdmitTwoProjectsOneOn(t *testing.T) {
	on := switchedProject(t, "on")
	off, _ := aggregate.NewProject("off", "off", []string{"/tmp/off"}, time.Now())
	offV := *off
	g := New(fakeProjects{list: []aggregate.Project{on, offV}, on: map[string]bool{"on": true}},
		fakeRooms{project: map[string]string{"c1": "off"}}, &fakeForward{})
	// Room in the off project, but content declared of the on project.
	ctx := dservice.WithConversationID(context.Background(), "c1")
	ctx = dservice.WithContentOf(ctx, "on")
	err := g.Admit(ctx, cloudProvider(t), model(t, "gpt-5"))
	if !errors.Is(err, ErrRefused) {
		t.Fatal("mixed content admitted to a cloud model")
	}
}

func TestAdmitUnmintedRoomReadsBoundProject(t *testing.T) {
	// The first turn resolves its model before the send job persists the
	// room: the stored read answers not-found and the aggregate's binding
	// is the claim. Regression: this used to refuse every first turn as
	// undeclared while any project was switched on.
	p := switchedProject(t, "proj1")
	fw := &fakeForward{}
	g := New(fakeProjects{list: []aggregate.Project{p}, on: map[string]bool{"proj1": true}},
		fakeRooms{notFound: map[string]bool{"c_new": true}}, fw)
	ctx := dservice.WithConversationID(context.Background(), "c_new")
	ctx = dservice.WithRoomProject(ctx, "proj1")
	if err := g.Admit(ctx, localProvider(t), model(t, "llama3.2")); err != nil {
		t.Fatalf("local model in bound project refused: %v", err)
	}
	if fw.calls != 1 {
		t.Fatalf("forwarder calls = %d, want the local pair probed once", fw.calls)
	}
	err := g.Admit(ctx, cloudProvider(t), model(t, "gpt-5"))
	var r *Refusal
	if !errors.As(err, &r) || r.Kind != RefuseCloudProvider {
		t.Fatalf("cloud model in bound project: %v", err)
	}
}

func TestAdmitUnmintedRoomNoProjectAdmits(t *testing.T) {
	// An unminted room whose aggregate names no project carries no
	// switched content: the binding of "" is the answer, not a refusal.
	p := switchedProject(t, "proj1")
	g := New(fakeProjects{list: []aggregate.Project{p}, on: map[string]bool{"proj1": true}},
		fakeRooms{notFound: map[string]bool{"c_new": true}}, &fakeForward{ans: false})
	ctx := dservice.WithConversationID(context.Background(), "c_new")
	ctx = dservice.WithRoomProject(ctx, "")
	if err := g.Admit(ctx, cloudProvider(t), model(t, "gpt-5")); err != nil {
		t.Fatalf("project-less unminted room refused: %v", err)
	}
}

func TestAdmitUnmintedRoomWithoutBindingRefused(t *testing.T) {
	// No aggregate binding and no stored record: whose content the call
	// carries is still unknowable — fail closed.
	p := switchedProject(t, "proj1")
	g := New(fakeProjects{list: []aggregate.Project{p}, on: map[string]bool{"proj1": true}},
		fakeRooms{notFound: map[string]bool{"c_new": true}}, &fakeForward{})
	ctx := dservice.WithConversationID(context.Background(), "c_new")
	err := g.Admit(ctx, localProvider(t), model(t, "m"))
	var r *Refusal
	if !errors.As(err, &r) || r.Kind != RefuseUndeclared {
		t.Fatalf("unbound unminted room: %v", err)
	}
}

func TestAdmitBoundProjectUnionsStoredProject(t *testing.T) {
	// The binding adds to the stored answer, never replaces it: a room
	// the store places in the switched project stays gated even when the
	// aggregate in hand names another (off) project.
	on := switchedProject(t, "on")
	off, _ := aggregate.NewProject("off", "off", []string{"/tmp/off"}, time.Now())
	g := New(fakeProjects{list: []aggregate.Project{on, *off}, on: map[string]bool{"on": true}},
		fakeRooms{project: map[string]string{"c1": "on"}}, &fakeForward{})
	ctx := dservice.WithConversationID(context.Background(), "c1")
	ctx = dservice.WithRoomProject(ctx, "off")
	err := g.Admit(ctx, cloudProvider(t), model(t, "gpt-5"))
	var r *Refusal
	if !errors.As(err, &r) || r.Kind != RefuseCloudProvider {
		t.Fatalf("stored switched project ignored: %v", err)
	}
}

func TestAdmitUnreadableRoomStillRefused(t *testing.T) {
	// A binding does not excuse a real read failure — only not-found.
	p := switchedProject(t, "proj1")
	g := New(fakeProjects{list: []aggregate.Project{p}, on: map[string]bool{"proj1": true}},
		fakeRooms{err: errors.New("disk gone")}, &fakeForward{})
	ctx := dservice.WithConversationID(context.Background(), "c1")
	ctx = dservice.WithRoomProject(ctx, "proj1")
	if err := g.Admit(ctx, localProvider(t), model(t, "m")); !errors.Is(err, ErrRefused) {
		t.Fatal("unreadable room state admitted")
	}
}

func TestAdmitAgentRefusedInSwitchedRoom(t *testing.T) {
	p := switchedProject(t, "proj1")
	g := New(fakeProjects{list: []aggregate.Project{p}, on: map[string]bool{"proj1": true}},
		fakeRooms{project: map[string]string{"c1": "proj1"}}, &fakeForward{})
	ctx := dservice.WithConversationID(context.Background(), "c1")
	if err := g.AdmitAgent(ctx); !errors.Is(err, ErrRefused) {
		t.Fatal("agent admitted in a switched room")
	}
	// Outside any switched project the agent passes.
	if err := g.AdmitAgent(dservice.WithConversationID(context.Background(), "c2")); err != nil {
		t.Fatalf("agent refused outside the rule: %v", err)
	}
}

func TestMayHandTo(t *testing.T) {
	on := switchedProject(t, "on")
	off, _ := aggregate.NewProject("off", "off", []string{"/tmp/off"}, time.Now())
	offV := *off
	g := New(fakeProjects{list: []aggregate.Project{on, offV}, on: map[string]bool{"on": true}},
		fakeRooms{project: map[string]string{"in": "on", "out": "off"}}, &fakeForward{})
	ctx := context.Background()
	ok, err := g.MayHandTo(ctx, "on", "in", "")
	if err != nil || !ok {
		t.Fatalf("switched→switched = %v, %v", ok, err)
	}
	ok, err = g.MayHandTo(ctx, "on", "out", "")
	if err != nil || ok {
		t.Fatalf("switched→outside = %v, %v", ok, err)
	}
	ok, err = g.MayHandTo(ctx, "off", "out", "")
	if err != nil || !ok {
		t.Fatalf("outside→outside = %v, %v", ok, err)
	}
}
