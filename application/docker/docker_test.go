package appdocker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repodocker "github.com/jahrulnr/nusashell/infrastructure/repository/docker"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// fakeEngine is a Docker that exists in memory.
type fakeEngine struct {
	dservice.DockerEngine // a method it lacks is one no test uses

	mu       sync.Mutex
	status   dservice.DockerStatus
	images   map[string]bool
	builds   int
	buildErr error
	building chan struct{} // a build waits for it when set
	made     map[string]dservice.DockerPresence
	runs     []string
	exit     int
	env      map[string]string
	far      chan struct{} // what is on a saved host answers once it closes
}

func newEngine() *fakeEngine {
	return &fakeEngine{status: dservice.DockerStatus{State: dservice.DockerReady, Endpoint: dservice.DockerEndpoint{ID: "context/default", Name: "default"}},
		images: map[string]bool{}, made: map[string]dservice.DockerPresence{}}
}

func (e *fakeEngine) set(f func()) { e.mu.Lock(); defer e.mu.Unlock(); f() }

func (e *fakeEngine) Endpoints(context.Context) []dservice.DockerEndpoint { return nil }
func (e *fakeEngine) Status(_ context.Context, endpoint string) dservice.DockerStatus {
	e.mu.Lock()
	defer e.mu.Unlock()
	st := e.status
	if endpoint != "" {
		st.Endpoint.ID = endpoint
	}
	return st
}

func (e *fakeEngine) Build(ctx context.Context, _, _, _ string, log io.Writer) (dservice.DockerImage, error) {
	e.mu.Lock()
	wait := e.building
	e.builds++
	id, err := fmt.Sprintf("sha256:%d", e.builds), e.buildErr
	e.mu.Unlock()
	_, _ = io.WriteString(log, "step 1\n")
	if wait != nil {
		select {
		case <-wait:
		case <-ctx.Done():
			return dservice.DockerImage{}, ctx.Err()
		}
	}
	if err != nil {
		return dservice.DockerImage{}, err
	}
	e.set(func() { e.images[id] = true })
	return dservice.DockerImage{ID: id, Git: true}, nil
}

func (e *fakeEngine) HasImage(_ context.Context, _, image string) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.images[image], nil
}
func (e *fakeEngine) RemoveImage(_ context.Context, _, image string) error {
	e.set(func() { delete(e.images, image) })
	return nil
}
func (e *fakeEngine) RemoveTemplateImage(context.Context, string, string) error { return nil }

func (e *fakeEngine) Presence(_ context.Context, c aggregate.DockerContainer) (dservice.DockerPresence, error) {
	if onHost(c.Endpoint()) && e.far != nil {
		<-e.far
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.status.State != dservice.DockerReady {
		return dservice.DockerPresence{}, &dservice.DockerCallError{Code: dservice.DockerCodeUnavailable, Err: errors.New("no answer")}
	}
	return e.made[c.ID()], nil
}

func (e *fakeEngine) Ensure(_ context.Context, c aggregate.DockerContainer) (dservice.DockerFresh, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	was := e.made[c.ID()]
	e.made[c.ID()] = dservice.DockerPresence{Container: true, Running: true, Volume: true}
	return dservice.DockerFresh{Started: !was.Running, Container: !was.Container, Volume: !was.Volume}, nil
}

func (e *fakeEngine) Stop(_ context.Context, c aggregate.DockerContainer) error {
	e.set(func() { p := e.made[c.ID()]; p.Running = false; e.made[c.ID()] = p })
	return nil
}

func (e *fakeEngine) Remove(_ context.Context, c aggregate.DockerContainer) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.status.State != dservice.DockerReady {
		return &dservice.DockerCallError{Code: dservice.DockerCodeUnavailable, Err: errors.New("no answer")}
	}
	delete(e.made, c.ID())
	return nil
}

func (e *fakeEngine) Run(_ context.Context, _ aggregate.DockerContainer, script string, env map[string]string, log io.Writer) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.runs, e.env = append(e.runs, script), env
	_, _ = io.WriteString(log, "cloning\n")
	return e.exit, nil
}

func (e *fakeEngine) Listening(context.Context, aggregate.DockerContainer) ([]int, error) {
	return []int{3000}, nil
}

// Dial answers a port that says what it hears.
func (e *fakeEngine) Dial(context.Context, aggregate.DockerContainer, int) (io.ReadWriteCloser, error) {
	here, there := net.Pipe()
	go func() { _, _ = io.Copy(there, there); _ = there.Close() }()
	return here, nil
}

type fakeSetup struct {
	offer   dservice.DockerSetupOffer
	restart string
	ran     []dservice.DockerSetupRun
	done    chan struct{}
}

func (s *fakeSetup) Offer(context.Context, dservice.DockerStatus) dservice.DockerSetupOffer {
	return s.offer
}
func (s *fakeSetup) Guide(context.Context) dservice.DockerGuide {
	return dservice.DockerGuide{System: "Test"}
}
func (s *fakeSetup) Run(_ context.Context, _ dservice.DockerStatus, in dservice.DockerSetupRun, _ func(context.Context) bool, step func(string), _ io.Writer) (string, error) {
	step("Installing")
	s.ran = append(s.ran, in)
	defer close(s.done)
	return s.restart, nil
}

type rig struct {
	*App
	engine  *fakeEngine
	setup   *fakeSetup
	threads map[string][]Thread
	login   bool
	jobs    chan Job
}

func newRig(t *testing.T) *rig {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{engine: newEngine(), setup: &fakeSetup{done: make(chan struct{})}, login: true, jobs: make(chan Job, 256)}
	r.App = New(Deps{Store: repodocker.New(db), Engine: r.engine, Setup: r.setup, Secrets: secrets,
		Threads:       func(context.Context) (map[string][]Thread, error) { return r.threads, nil },
		LoginRequired: func() bool { return r.login }, Notify: func(j Job) { r.jobs <- j }})
	t.Cleanup(func() { r.Shutdown(); _ = db.Close() })
	return r
}

// ended waits for a job to end and answers it.
func (r *rig) ended(t *testing.T, id string) Job {
	t.Helper()
	for {
		select {
		case j := <-r.jobs:
			if j.ID == id && j.Phase != PhaseRunning {
				return j
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("the job %s never ended", id)
		}
	}
}

// built keeps a template and waits for its image.
func (r *rig) built(t *testing.T, in TemplateInput) TemplateView {
	t.Helper()
	v, err := r.CreateTemplate(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if j := r.ended(t, v.ID); j.Phase != PhaseDone {
		t.Fatalf("build = %+v", j)
	}
	return v
}

func input(name string, change func(*Settings)) TemplateInput {
	in := TemplateInput{Name: name, Dockerfile: "FROM alpine:3\n", Settings: DefaultSettings()}
	if change != nil {
		change(&in.Settings)
	}
	return in
}

func (r *rig) container(t *testing.T, template string) ContainerView {
	t.Helper()
	c, err := r.CreateContainer(t.Context(), template, "")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (r *rig) state(t *testing.T, id string) ContainerView {
	t.Helper()
	c, err := r.Container(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestTemplateBuildsAndKeepsTheOldImageWhenANewTextFails(t *testing.T) {
	r := newRig(t)
	v := r.built(t, input("Box", nil))
	if !slices.ContainsFunc(must(r.Templates(t.Context())), func(x TemplateView) bool { return x.ID == v.ID && x.State == TemplateReady && x.Git }) {
		t.Fatal("the built template is not ready")
	}
	r.engine.set(func() { r.engine.buildErr = errors.New("log\nRUN false returned 1") })
	in := input("Box", nil)
	in.Dockerfile, in.UpdatedAt = "FROM alpine:3\nRUN false\n", v.UpdatedAt
	if _, err := r.UpdateTemplate(t.Context(), v.ID, in); err != nil {
		t.Fatal(err)
	}
	if j := r.ended(t, v.ID); j.Phase != PhaseFailed || j.Error != "RUN false returned 1" || !strings.Contains(j.Log, "step 1") {
		t.Fatalf("job = %+v", j)
	}
	got := must(r.Templates(t.Context()))[0]
	if got.State != TemplateOutdated || got.Error == "" {
		t.Fatalf("template = %+v", got)
	}
	if c := r.container(t, v.ID); c.State != ContainerNew {
		t.Fatalf("the older image does not serve: %+v", c)
	}
	// Somebody else's edit in between is not overwritten.
	if _, err := r.UpdateTemplate(t.Context(), v.ID, in); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("stale edit = %v", err)
	}
}

func TestStoppedBuildIsNoFailure(t *testing.T) {
	r := newRig(t)
	r.engine.building = make(chan struct{})
	v, err := r.CreateTemplate(t.Context(), input("Box", nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Cancel(v.ID); err != nil {
		t.Fatal(err)
	}
	if j := r.ended(t, v.ID); j.Phase != PhaseStopped || j.Error != "" {
		t.Fatalf("job = %+v", j)
	}
	if got := must(r.Templates(t.Context()))[0]; got.State != TemplateUnbuilt || got.Error != "" {
		t.Fatalf("template = %+v", got)
	}
}

func TestContainerWaitsForItsSetupCommandAndGetsItsSecrets(t *testing.T) {
	r := newRig(t)
	in := input("Shop", func(s *Settings) { s.Setup, s.Secrets = "git clone x .", []string{"TOKEN"} })
	if _, err := r.CreateTemplate(t.Context(), in); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("a secret without a value = %v", err)
	}
	in.SecretValues = map[string]string{"TOKEN": "s3cret"}
	c := r.container(t, r.built(t, in).ID)
	opened, err := r.Open(t.Context(), c.ID)
	if err != nil || opened.Secrets["TOKEN"] != "s3cret" {
		t.Fatalf("open = %+v, %v", opened, err)
	}
	if !slices.Equal(r.engine.runs, []string{"git clone x ."}) || r.engine.env["TOKEN"] != "s3cret" {
		t.Fatalf("setup ran %q with %v", r.engine.runs, r.engine.env)
	}
	if got := r.state(t, c.ID); got.Setup != aggregate.DockerSetupDone || got.State != ContainerRunning {
		t.Fatalf("container = %+v", got)
	}
	// Opened again, and stopped and started, it does not set up twice.
	if _, err := r.StopContainer(t.Context(), c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Open(t.Context(), c.ID); err != nil || len(r.engine.runs) != 1 {
		t.Fatalf("runs = %q, %v", r.engine.runs, err)
	}
}

func TestFailedSetupIsToldOnceAndCanRunAgain(t *testing.T) {
	r := newRig(t)
	r.engine.exit = 128
	c := r.container(t, r.built(t, input("Shop", func(s *Settings) { s.Setup = "git clone x ." })).ID)
	if _, err := r.Open(t.Context(), c.ID); err != nil {
		t.Fatal(err)
	}
	if note := r.Note(c.ID); !strings.Contains(note, "exit status 128") || r.Note(c.ID) != "" {
		t.Fatalf("note = %q", note)
	}
	if got := r.state(t, c.ID); got.Setup != aggregate.DockerSetupFailed || !strings.Contains(got.SetupLog, "cloning") {
		t.Fatalf("container = %+v", got)
	}
	r.engine.set(func() { r.engine.exit = 0 })
	if _, err := r.RunSetup(t.Context(), c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Open(t.Context(), c.ID); err != nil { // waits for it
		t.Fatal(err)
	}
	if got := r.state(t, c.ID); got.Setup != aggregate.DockerSetupDone {
		t.Fatalf("container = %+v", got)
	}
}

func TestContainerDeletedOutsideComesBackAndSaysWhatIsGone(t *testing.T) {
	r := newRig(t)
	c := r.container(t, r.built(t, input("Box", nil)).ID)
	for _, tc := range []struct {
		left dservice.DockerPresence
		want string
	}{
		{dservice.DockerPresence{Volume: true}, "are still there"},
		{dservice.DockerPresence{}, "made again, empty"},
	} {
		if _, err := r.Open(t.Context(), c.ID); err != nil {
			t.Fatal(err)
		}
		r.Note(c.ID)
		r.engine.set(func() { r.engine.made[c.ID] = tc.left })
		if got := r.state(t, c.ID); got.State != ContainerMissing {
			t.Fatalf("state = %s", got.State)
		}
		if _, err := r.Open(t.Context(), c.ID); err != nil {
			t.Fatal(err)
		}
		if note := r.Note(c.ID); !strings.Contains(note, tc.want) {
			t.Fatalf("note = %q, want %q in it", note, tc.want)
		}
	}
}

// A container with internet reaches what listens on this computer's own
// address under Docker Desktop, and the API admits every local process
// while it asks for no login.
func TestContainerWithInternetWaitsForALoginWhereItReachesThisComputer(t *testing.T) {
	r := newRig(t)
	r.login = false
	r.engine.status.HostLoopback = true
	open := r.container(t, r.built(t, input("Open", nil)).ID)
	shut := r.container(t, r.built(t, input("Shut", func(s *Settings) { s.Internet = false })).ID)
	if _, err := r.Open(t.Context(), open.ID); err == nil || codeOf(err) != "docker_needs_login" {
		t.Fatalf("open = %v", err)
	}
	if _, err := r.Open(t.Context(), shut.ID); err != nil {
		t.Fatalf("one without internet = %v", err)
	}
	r.login = true
	if _, err := r.Open(t.Context(), open.ID); err != nil {
		t.Fatalf("with a login = %v", err)
	}
}

func TestIdleContainersStopAndUnusedOnesAreForgotten(t *testing.T) {
	r := newRig(t)
	tpl := r.built(t, input("Box", nil)).ID
	busy, idle, unused := r.container(t, tpl), r.container(t, tpl), r.container(t, tpl)
	kept := r.container(t, tpl)
	r.threads = map[string][]Thread{kept.ID: {{ID: "c_1"}}}
	for _, c := range []ContainerView{busy, idle} {
		if _, err := r.Open(t.Context(), c.ID); err != nil {
			t.Fatal(err)
		}
	}
	release := r.Hold(busy.ID)
	r.stopIdle(time.Now().Add(25 * time.Hour))
	if got := r.state(t, busy.ID); got.State != ContainerRunning || !got.Busy {
		t.Fatalf("the busy one = %+v", got)
	}
	if got := r.state(t, idle.ID); got.State != ContainerStopped {
		t.Fatalf("the idle one = %+v", got)
	}
	if _, err := r.Container(t.Context(), unused.ID); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("one nobody worked in = %v", err)
	}
	if got := r.state(t, kept.ID); len(got.Threads) != 1 {
		t.Fatalf("one a thread was sent to = %+v", got)
	}
	release()
	r.stopIdle(time.Now().Add(25 * time.Hour))
	if got := r.state(t, busy.ID); got.State != ContainerStopped {
		t.Fatalf("after its work = %+v", got)
	}
}

func TestContainersLeftRunningStopAtStart(t *testing.T) {
	r := newRig(t)
	c := r.container(t, r.built(t, input("Box", nil)).ID)
	if _, err := r.Open(t.Context(), c.ID); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	delete(r.boxes, c.ID) // as a server that just started knows it
	r.mu.Unlock()
	r.stopLeftovers()
	if got := r.state(t, c.ID); got.State != ContainerStopped {
		t.Fatalf("container = %+v", got)
	}
}

func TestDeleteNeedsDockerUnlessForgotten(t *testing.T) {
	r := newRig(t)
	c := r.container(t, r.built(t, input("Box", nil)).ID)
	if _, err := r.Open(t.Context(), c.ID); err != nil {
		t.Fatal(err)
	}
	r.engine.set(func() { r.engine.status.State = dservice.DockerStopped })
	if got := r.state(t, c.ID); got.State != ContainerUnknown {
		t.Fatalf("state = %s", got.State)
	}
	if err := r.DeleteContainer(t.Context(), c.ID, false); apperror.As(err).Code() != dservice.DockerCodeUnavailable {
		t.Fatalf("delete = %v", err)
	}
	if err := r.DeleteContainer(t.Context(), c.ID, true); err != nil {
		t.Fatal(err)
	}
	if list := must(r.Containers(t.Context())); len(list) != 0 {
		t.Fatalf("containers = %+v", list)
	}
}

func TestOpenPortLeadsIntoTheContainerFromHereOnly(t *testing.T) {
	r := newRig(t)
	c := r.container(t, r.built(t, input("Box", nil)).ID)
	p, err := r.OpenPort(t.Context(), c.ID, 3000)
	if err != nil || p.Local == 0 {
		t.Fatalf("port = %+v, %v", p, err)
	}
	if got := must(r.Ports(t.Context(), c.ID)); !slices.Equal(got, []PortView{p}) {
		t.Fatalf("ports = %+v", got)
	}
	conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", fmt.Sprint(p.Local)))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	buf := make([]byte, 4)
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("read %q, %v", buf, err)
	}
	_ = conn.Close()
	if err := r.ClosePort(c.ID, 3000); err != nil {
		t.Fatal(err)
	}
	if conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", fmt.Sprint(p.Local))); err == nil {
		_ = conn.Close()
		t.Fatal("the closed port still answers")
	}
}

func TestExportedTemplateComesBackWithoutItsSecrets(t *testing.T) {
	r := newRig(t)
	in := input("Web shop", func(s *Settings) { s.Env, s.Secrets, s.MemoryMB = map[string]string{"A": "1"}, []string{"TOKEN"}, 512 })
	in.SecretValues = map[string]string{"TOKEN": "s3cret"}
	v := r.built(t, in)
	name, text, err := r.Export(t.Context(), v.ID)
	if err != nil || name != "Web-shop.Dockerfile" || !strings.HasPrefix(text, "FROM alpine:3\n") || strings.Contains(text, "s3cret") {
		t.Fatalf("export = %q, %q, %v", name, text, err)
	}
	back, err := r.Import(name, strings.ReplaceAll(text, "\n", "\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if back.Name != in.Name || back.Dockerfile != in.Dockerfile || back.Settings.MemoryMB != 512 || back.Settings.Env["A"] != "1" || !slices.Equal(back.Settings.Secrets, []string{"TOKEN"}) {
		t.Fatalf("import = %+v", back)
	}
	// A Dockerfile from anywhere else works too; something else does not.
	if plain, err := r.Import("api.Dockerfile", "FROM node\n"); err != nil || plain.Name != "api" {
		t.Fatalf("plain = %+v, %v", plain, err)
	}
	if _, err := r.Import("notes.txt", "hello"); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("notes = %v", err)
	}
}

func TestEveryStarterIsAValidTemplate(t *testing.T) {
	for _, s := range Starters() {
		if _, err := aggregate.NewDockerTemplate("", s.Template.spec(), aggregate.DockerBuild{}, time.Now(), time.Now()); err != nil {
			t.Errorf("%s: %v", s.ID, err)
		}
	}
}

func TestSetupAsksForTermsAndGoesOnAfterARestart(t *testing.T) {
	r := newRig(t)
	if _, err := r.Setup(t.Context(), dservice.DockerSetupRun{Action: "install"}); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("setup of a working Docker = %v", err)
	}
	r.engine.set(func() { r.engine.status.State = dservice.DockerMissing })
	r.setup.offer = dservice.DockerSetupOffer{Action: "install", CanRun: true, Terms: &dservice.DockerTerms{}}
	if _, err := r.Setup(t.Context(), dservice.DockerSetupRun{Action: "install"}); apperror.As(err).StatusCode() != 400 || len(r.setup.ran) != 0 {
		t.Fatalf("setup without the terms = %v, ran %v", err, r.setup.ran)
	}
	r.setup.restart = dservice.DockerRestartComputer
	in := dservice.DockerSetupRun{Action: "install", AcceptTerms: true}
	if _, err := r.Setup(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	if j := r.ended(t, setupJob); j.Code != "docker_restart_computer" {
		t.Fatalf("job = %+v", j)
	}
	kept, err := r.d.Store.State(t.Context(), drepo.DockerInstallState)
	var saved dservice.DockerSetupRun
	if err != nil || json.Unmarshal([]byte(kept), &saved) != nil || saved != in {
		t.Fatalf("kept = %q, %v", kept, err)
	}
	// The next start goes on, once.
	r.setup.restart, r.setup.done = "", make(chan struct{})
	r.resumeInstall()
	if j := r.ended(t, setupJob); j.Phase != PhaseDone || len(r.setup.ran) != 2 {
		t.Fatalf("job = %+v, ran %v", j, r.setup.ran)
	}
	if kept, _ := r.d.Store.State(t.Context(), drepo.DockerInstallState); kept != "" {
		t.Fatalf("still kept: %q", kept)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// A template on another host is built there and its containers stay there. A
// host that takes its time holds up no list, and is announced when it answers.
func TestHosts(t *testing.T) {
	r := newRig(t)
	ctx := t.Context()
	changed := make(chan string, 8)
	r.UseEvents(func(id string) { changed <- id }, func(j Job) { r.jobs <- j })
	host, err := r.CreateHost(ctx, HostInput{Name: "Server", Address: "10.0.0.4:2375"})
	if err != nil || host.Address != "tcp://10.0.0.4:2375" || !host.Open {
		t.Fatalf("host = %+v, %v", host, err)
	}
	if _, err := r.CreateHost(ctx, HostInput{Name: "Web", Address: "https://server"}); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("an address Docker has no use for = %v", err)
	}
	in := input("Far", nil)
	in.HostID = "dhost_gone"
	if _, err := r.CreateTemplate(ctx, in); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("a template on a host that is not there = %v", err)
	}
	in.HostID = host.ID
	tpl := r.built(t, in)
	near := r.container(t, r.built(t, input("Near", nil)).ID)
	far := r.container(t, tpl.ID)
	if far.Host != "Server" || far.HostID != host.ID || near.Host != "" {
		t.Fatalf("far = %+v, near = %+v", far, near)
	}
	for _, c := range []string{near.ID, far.ID} {
		if _, err := r.Open(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	r.engine.far = make(chan struct{})
	began := time.Now()
	list, err := r.Containers(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("containers = %+v, %v", list, err)
	}
	for _, c := range list {
		if want := map[string]string{near.ID: ContainerRunning, far.ID: ContainerUnknown}[c.ID]; c.State != want {
			t.Errorf("%s is %s, want %s", c.Name, c.State, want)
		}
	}
	if took := time.Since(began); took > stateWait+time.Second {
		t.Fatalf("the list took %s", took)
	}
	close(r.engine.far)
	for id := ""; id != far.ID; {
		select {
		case id = <-changed:
		case <-time.After(5 * time.Second):
			t.Fatal("the late answer was not announced")
		}
	}

	if err := r.DeleteHost(ctx, host.ID, false); apperror.As(err).Code() != "docker_host_in_use" {
		t.Fatalf("removing a host with a container on it = %v", err)
	}
	if err := r.DeleteHost(ctx, host.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Container(ctx, far.ID); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("its container = %v", err)
	}
	templates, err := r.Templates(ctx)
	if err != nil || templates[0].HostID != "" || templates[0].State != TemplateUnbuilt {
		t.Fatalf("its template = %+v, %v", templates, err)
	}
}
