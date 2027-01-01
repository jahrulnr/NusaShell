package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	reporemoteworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/remoteworkspace"
	"github.com/jahrulnr/nusashell/infrastructure/service/remote"
)

// live answers an engine on this computer's Docker. Without one these tests
// have nothing to test; NUSASHELL_DOCKER_TEST=1 makes that a failure.
func live(t *testing.T) *Engine {
	t.Helper()
	e := New()
	if st := e.Status(t.Context(), ""); st.State != dservice.DockerReady {
		if os.Getenv("NUSASHELL_DOCKER_TEST") != "" {
			t.Fatalf("Docker is %s: %s", st.State, st.Message)
		}
		t.Skipf("Docker is %s: %s", st.State, st.Message)
	}
	return e
}

func template(t *testing.T, spec aggregate.DockerTemplateSpec) aggregate.DockerTemplate {
	t.Helper()
	spec.Name = "Test"
	tpl, err := aggregate.NewDockerTemplate("", spec, aggregate.DockerBuild{}, time.Now(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return tpl
}

const testDockerfile = "FROM alpine:3.22\nRUN apk add --no-cache git >/dev/null 2>&1 || true\n"

// container builds dockerfile and runs a container from it.
func container(t *testing.T, e *Engine, dockerfile string, s aggregate.DockerSettings) (aggregate.DockerContainer, *Box) {
	t.Helper()
	ctx := t.Context()
	tpl := template(t, aggregate.DockerTemplateSpec{Dockerfile: dockerfile, Settings: s})
	var log bytes.Buffer
	img, err := e.Build(ctx, "", tpl.ID(), dockerfile, &log)
	if err != nil {
		t.Fatalf("build: %v\n%s", err, log.String())
	}
	t.Cleanup(func() { _ = e.RemoveTemplateImage(context.Background(), "", tpl.ID()) })
	tpl.Built(aggregate.DockerBuild{Endpoint: e.Status(ctx, "").Endpoint.ID, Image: img.ID})
	rec, err := aggregate.NewDockerContainer("Test 1", tpl, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Remove(context.Background(), rec); err != nil {
			t.Error(err)
		}
	})
	fresh, err := e.Ensure(ctx, rec)
	if err != nil {
		t.Fatal(err)
	}
	if !fresh.Container || !fresh.Volume || !fresh.Started {
		t.Fatalf("fresh = %+v", fresh)
	}
	box, err := e.Box(ctx, rec, map[string]string{"TOKEN": "s3cret"})
	if err != nil {
		t.Fatal(err)
	}
	return rec, box
}

// One container carries the checks that only need one running.
func TestLiveContainer(t *testing.T) {
	e := live(t)
	rec, box := container(t, e, testDockerfile+"RUN adduser -D dev\nUSER dev\n", aggregate.DockerSettings{MemoryMB: 128, CPUs: 1, Env: map[string]string{"GREETING": "hi there"}})
	run := func(t *testing.T, cmd remote.Command) (string, remote.Exit) {
		t.Helper()
		p, err := box.Start(t.Context(), cmd)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		exit := p.Drain(&out)
		return out.String(), exit
	}

	t.Run("command", func(t *testing.T) {
		out, exit := run(t, remote.Command{Script: `pwd; id -un; echo "$GREETING $TOKEN $EXTRA"; cat; echo oops >&2; exit 3`,
			Dir: "/workspace", Stdin: strings.NewReader("from stdin\n"), Env: map[string]string{"EXTRA": "x"}})
		if want := "/workspace\ndev\nhi there s3cret x\nfrom stdin\noops\n"; out != want || exit != (remote.Exit{Code: 3}) {
			t.Fatalf("out = %q, exit = %+v", out, exit)
		}
		if _, err := box.Start(t.Context(), remote.Command{Script: "true", Dir: "/nowhere"}); err == nil || !strings.Contains(err.Error(), "/nowhere") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("secrets stay out of the settings", func(t *testing.T) {
		out, err := output(t.Context(), dservice.DockerEndpoint{}, "inspect", containerName(rec.ID()))
		if err != nil || strings.Contains(string(out), "s3cret") || !strings.Contains(string(out), "GREETING=hi there") {
			t.Fatalf("err = %v, leaked = %v", err, strings.Contains(string(out), "s3cret"))
		}
	})
	t.Run("stop reaches the whole group", func(t *testing.T) {
		p, err := box.Start(t.Context(), remote.Command{Script: "sleep 301 & sleep 302; echo done"})
		if err != nil {
			t.Fatal(err)
		}
		go func() { _, _ = io.Copy(io.Discard, p) }()
		if err := p.Stop(); err != nil {
			t.Fatal(err)
		}
		p.Wait()
		if out, _ := run(t, remote.Command{Script: "ps"}); strings.Contains(out, "sleep 30") {
			t.Fatalf("still running:\n%s", out)
		}
	})
	t.Run("out of memory", func(t *testing.T) {
		if out, exit := run(t, remote.Command{Script: "kill -9 $$"}); exit.Code != 137 || strings.Contains(out, "out of memory") {
			t.Fatalf("a plain kill: out = %q, exit = %+v", out, exit)
		}
		if out, exit := run(t, remote.Command{Script: "exec tail /dev/zero"}); exit.Code != 137 || !strings.Contains(out, "out of memory") {
			t.Fatalf("out = %q, exit = %+v", out, exit)
		}
	})
	t.Run("canceled start", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		p, err := box.Start(ctx, remote.Command{Script: "sleep 303"})
		if err != nil {
			t.Fatal(err)
		}
		stop := context.AfterFunc(ctx, p.Kill)
		defer stop()
		cancel()
		if exit := p.Drain(io.Discard); exit.Signal != "signal: killed" {
			t.Fatalf("exit = %+v", exit)
		}
	})
	t.Run("terminal", func(t *testing.T) {
		p, err := box.Start(t.Context(), remote.Command{Script: "stty size; cat", TTY: true})
		if err != nil {
			t.Fatal(err)
		}
		buf, got := make([]byte, 256), ""
		for !strings.Contains(got, "24 80") {
			n, err := p.Read(buf)
			if got += string(buf[:n]); err != nil {
				t.Fatalf("%v: %q", err, got)
			}
		}
		if err := p.Resize(100, 40); err != nil {
			t.Fatal(err)
		}
		if err := p.Interrupt(); err != nil {
			t.Fatal(err)
		}
		if exit := p.Drain(io.Discard); exit.Code != 130 {
			t.Fatalf("exit = %+v", exit)
		}
	})
	t.Run("background child", func(t *testing.T) {
		start := time.Now()
		out, exit := run(t, remote.Command{Script: "sleep 30 & echo started"})
		if out != "started\n" || exit.Code != 0 || time.Since(start) > 8*time.Second {
			t.Fatalf("out = %q, exit = %+v after %s", out, exit, time.Since(start))
		}
	})

	ws := reporemoteworkspace.Remote{Scheme: "docker", Target: rec.ID(), Connect: func(context.Context) (reporemoteworkspace.Connection, error) { return box, nil }}
	t.Run("files", func(t *testing.T) {
		s, err := ws.Open(t.Context(), "/workspace")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.MkdirAll("a/b c", 0o755); err != nil {
			t.Fatal(err)
		}
		big := strings.Repeat("0123456789abcdef", 1<<16) + "\r\nend"
		if err := s.WriteFile("a/b c/it's.txt", []byte(big), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, err := s.ReadFile("a/b c/it's.txt"); err != nil || string(got) != big {
			t.Fatalf("read %d bytes, %v", len(got), err)
		}
		out, _ := run(t, remote.Command{Dir: "/workspace", Script: `stat -c '%U %a' "a/b c/it's.txt"; ln -s /etc out; ln -s "b c" a/in; chmod 755 "a/b c/it's.txt"`})
		if out != "dev 644\n" {
			t.Fatalf("out = %q", out)
		}
		// An edit keeps the mode; a link inside works; one that leads out does not.
		if err := s.WriteFile("a/in/it's.txt", []byte("short"), 0o600); err != nil {
			t.Fatal(err)
		}
		info, err := s.Stat("a/b c/it's.txt")
		if err != nil || info.Mode() != 0o755 || info.Size() != 5 {
			t.Fatalf("info = %+v, %v", info, err)
		}
		if _, err := s.ReadFile("out/passwd"); !errors.Is(err, drepo.ErrPathEscapes) {
			t.Fatalf("err = %v", err)
		}
		if _, err := s.ReadFile("missing"); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("err = %v", err)
		}
		if _, err := s.Stat("a/b c/it's.txt/x"); err == nil {
			t.Fatal("a path through a file was found")
		}
		list, err := fs.ReadDir(s.FS(), "a")
		if err != nil || len(list) != 2 || list[0].Name() != "b c" || !list[0].IsDir() || list[1].Type() != fs.ModeSymlink {
			t.Fatalf("list = %v, %v", list, err)
		}
		if _, err := ws.Open(t.Context(), "/etc/passwd"); err == nil {
			t.Fatal("a file opened as a folder")
		}
	})
	t.Run("tree and search", func(t *testing.T) {
		var names []string
		if err := ws.Entries(t.Context(), "/workspace", func(rel string, _ bool) error { names = append(names, rel); return nil }); err != nil {
			t.Fatal(err)
		}
		if want := []string{"a", "a/b c", "a/b c/it's.txt", "a/in", "out"}; !slices.Equal(names, want) {
			t.Fatalf("names = %q", names)
		}
		var hit []string
		err := ws.Scan(t.Context(), "/workspace", drepo.TextScan{Names: []string{"a/b c/it's.txt"}, Literals: []string{"SHORT"}, FoldCase: true, MaxBytes: 1 << 20},
			func(name string, data []byte) error {
				if data != nil {
					hit = append(hit, name)
				}
				return nil
			})
		if err != nil || len(hit) != 1 {
			t.Fatalf("hit = %q, %v", hit, err)
		}
	})
	t.Run("ports", func(t *testing.T) {
		if _, err := output(t.Context(), dservice.DockerEndpoint{}, "exec", "-d", containerName(rec.ID()),
			"sh", "-c", `while :; do printf 'HTTP/1.0 200 OK\r\n\r\nhello' | nc -l -p 8123; done`); err != nil {
			t.Fatal(err)
		}
		var ports []int
		for end := time.Now().Add(5 * time.Second); !slices.Contains(ports, 8123) && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			ports, _ = e.Listening(t.Context(), rec)
		}
		conn, err := e.Dial(t.Context(), rec, 8123)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_, _ = io.WriteString(conn, "GET / HTTP/1.0\r\n\r\n")
		_ = conn.(interface{ CloseWrite() error }).CloseWrite()
		if got, _ := io.ReadAll(conn); !strings.HasSuffix(string(got), "hello") {
			t.Fatalf("ports = %v, got %q", ports, got)
		}
	})
	t.Run("archive", func(t *testing.T) {
		r, err := e.Archive(t.Context(), rec, "/workspace")
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		n := 0
		for tr := tar.NewReader(r); ; n++ {
			if _, err := tr.Next(); err != nil {
				break
			}
		}
		if n < 5 {
			t.Fatalf("%d entries", n)
		}
	})
	t.Run("made again with its files", func(t *testing.T) {
		if _, err := output(t.Context(), dservice.DockerEndpoint{}, "rm", "-f", containerName(rec.ID())); err != nil {
			t.Fatal(err)
		}
		if _, err := box.Start(t.Context(), remote.Command{Script: "true"}); err == nil {
			t.Fatal("a command ran in a container that is gone")
		}
		fresh, err := e.Ensure(t.Context(), rec)
		if err != nil || !fresh.Container || fresh.Volume {
			t.Fatalf("fresh = %+v, %v", fresh, err)
		}
		if out, _ := run(t, remote.Command{Dir: "/workspace", Script: `cat "a/b c/it's.txt"`}); out != "short" {
			t.Fatalf("out = %q", out)
		}
	})
	t.Run("usage", func(t *testing.T) {
		u, err := e.Usage(t.Context(), "", []string{rec.TemplateID()})
		if err != nil || u.Images[rec.TemplateID()] == 0 {
			t.Fatalf("usage = %+v, %v", u, err)
		}
	})
}

func TestLiveBuildErrors(t *testing.T) {
	e := live(t)
	for name, tc := range map[string]struct{ dockerfile, code, text string }{
		"copy":     {"FROM alpine:3.22\nCOPY app /app\n", dservice.DockerCodeBuildContext, "no folder to take files from"},
		"no shell": {"FROM scratch\nLABEL a=b\n", dservice.DockerCodeNoShell, "/bin/sh"},
		"command":  {"FROM alpine:3.22\nRUN exit 7\n", "", "exit code: 7"},
	} {
		t.Run(name, func(t *testing.T) {
			var log bytes.Buffer
			_, err := e.Build(t.Context(), "", "dtpl_"+strings.ReplaceAll(name, " ", ""), tc.dockerfile, &log)
			if err == nil || dservice.DockerCode(err) != tc.code || !strings.Contains(err.Error(), tc.text) {
				t.Fatalf("code = %q, err = %v", dservice.DockerCode(err), err)
			}
		})
	}
}
