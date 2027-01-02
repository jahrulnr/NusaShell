package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	appdocker "github.com/jahrulnr/nusashell/application/docker"
	appsshtarget "github.com/jahrulnr/nusashell/application/sshtarget"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/service/ssh/sshtest"
)

// secondDocker runs a Docker of its own inside a container: another engine
// with other images, reached by a socket and by TLS.
func secondDocker(t *testing.T) (socket, tlsAddress, certs string) {
	t.Helper()
	if os.Getenv("NUSASHELL_DOCKER_TEST") == "" {
		t.Skip("a second Docker takes a privileged container; NUSASHELL_DOCKER_TEST=1 runs this")
	}
	docker := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("docker", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	// A socket's path has to stay under 108 bytes.
	dir, err := os.MkdirTemp("", "nusadind")
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Base(dir)
	args := append([]string{"run", "-d", "--privileged", "--name", name, "-v", dir + ":/out", "-e", "DOCKER_TLS_CERTDIR=/out/certs", "-p", "127.0.0.1::2376"},
		strings.Fields(os.Getenv("NUSASHELL_SECOND_DOCKER_ARGS"))...)
	docker(append(args, "docker:dind", "--host=unix:///out/docker.sock")...)
	t.Cleanup(func() {
		_ = exec.Command("docker", "exec", name, "sh", "-c", "chmod -R a+rwX /out; rm -rf /out/*").Run()
		_ = exec.Command("docker", "rm", "-fv", name).Run()
		_ = os.RemoveAll(dir)
	})
	socket = filepath.Join(dir, "docker.sock")
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(200 * time.Millisecond) {
		_ = exec.Command("docker", "exec", name, "chmod", "-R", "a+rwX", "/out").Run()
		if exec.Command("docker", "-H", "unix://"+socket, "version").Run() == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the second Docker did not start:\n%s", docker("logs", name))
		}
	}
	_, port, _ := strings.Cut(docker("port", name, "2376/tcp"), ":")
	return socket, "127.0.0.1:" + strings.Fields(port)[0], filepath.Join(dir, "certs", "client")
}

// plainTCP is the address of a Docker that listens without certificates.
func plainTCP(t *testing.T, socket string) (address string, off func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, off := context.WithCancel(t.Context())
	context.AfterFunc(ctx, func() { _ = ln.Close() })
	t.Cleanup(off)
	go func() {
		for {
			near, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer near.Close()
				context.AfterFunc(ctx, func() { _ = near.Close() })
				far, err := net.Dial("unix", socket)
				if err != nil {
					return
				}
				defer far.Close()
				go func() { _, _ = io.Copy(far, near); _ = far.(*net.UnixConn).CloseWrite() }()
				_, _ = io.Copy(near, far)
			}()
		}
	}()
	return ln.Addr().String(), off
}

// A thread works in a container on another Docker, whichever way it is
// reached: through a saved SSH machine, over tcp with certificates, or
// without them.
func TestDockerHosts(t *testing.T) {
	socket, tlsAddress, certs := secondDocker(t)
	cfg := config.NewConfig()
	cfg.Storage.Dir = t.TempDir()
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	server := sshtest.Start(t)
	eng := composeTest(t, cfg, secrets, "", t.TempDir(), testCredentials{})
	app := eng.docker.app
	t.Cleanup(func() {
		eng.conversations.Shutdown(context.Background())
		app.Shutdown()
		eng.logger.Close()
		eng.db.Close()
	})
	ctx := t.Context()
	machines := appsshtarget.New(eng.ssh.targets, eng.ssh.pool, eng.ssh.secrets, eng.forgetSSHMachine)
	machine, err := machines.Create(ctx, appsshtarget.Input{Name: "server", Host: "127.0.0.1", Port: server.Port, Username: "me", IdentityFile: server.IdentityFile})
	if err != nil {
		t.Fatal(err)
	}
	if found, err := machines.Check(ctx, machine.ID); err != nil || found.HostKey == nil {
		t.Fatalf("machine = %+v, %v", found, err)
	} else if _, err := machines.Trust(ctx, machine.ID, found.HostKey.Fingerprint); err != nil {
		t.Fatal(err)
	}
	plain, off := plainTCP(t, socket)

	for _, in := range []appdocker.HostInput{
		{Name: "over ssh", MachineID: machine.ID, Address: socket},
		{Name: "over tls", Address: tlsAddress, Certs: certs},
		{Name: "over tcp", Address: plain},
	} {
		t.Run(in.Name, func(t *testing.T) {
			host, err := app.CreateHost(ctx, in)
			if err != nil || host.Open != (in.Name == "over tcp") {
				t.Fatalf("host = %+v, %v", host, err)
			}
			st, err := app.HostStatus(ctx, host.ID)
			if err != nil || st.State != dservice.DockerReady {
				t.Fatalf("status = %+v, %v", st, err)
			}
			settings := appdocker.DefaultSettings()
			settings.Internet = false
			tpl, err := app.CreateTemplate(ctx, appdocker.TemplateInput{Name: in.Name, Dockerfile: "FROM alpine/git:latest\nRUN echo made > /made\n", HostID: host.ID, Settings: settings})
			if err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(3 * time.Minute); tpl.State != appdocker.TemplateReady; time.Sleep(100 * time.Millisecond) {
				list, err := app.Templates(ctx)
				if err != nil {
					t.Fatal(err)
				}
				for _, x := range list {
					if x.ID == tpl.ID {
						tpl = x
					}
				}
				if tpl.Job != nil && tpl.Job.Phase == appdocker.PhaseFailed || time.Now().After(deadline) {
					t.Fatalf("build = %+v", tpl.Job)
				}
			}
			box, err := app.CreateContainer(ctx, tpl.ID, "")
			if err != nil || box.Host != in.Name {
				t.Fatalf("container = %+v, %v", box, err)
			}
			driver, err := eng.docker.driver(ctx, box.ID)
			if err != nil {
				t.Fatal(err)
			}
			room, err := aggregate.NewConversation("c_" + box.ID)
			if err == nil {
				err = errors.Join(room.SetEnvironment(enum.EnvironmentDocker, box.ID), eng.convs.Save(ctx, room))
			}
			if err != nil {
				t.Fatal(err)
			}
			call := func(name string, in map[string]any) string {
				t.Helper()
				tool, _ := driver.Tool(name)
				raw, _ := json.Marshal(in)
				c, err := entity.NewToolCall("call_"+name, name, string(raw), enum.TooltypeOrigin)
				if err != nil {
					t.Fatal(err)
				}
				res, err := tool.Execute(dservice.WithWorkspaceDir(dservice.WithConversationID(ctx, room.ID()), driver.FallbackRoot()), c, func(string) {})
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				return res.Text
			}
			call("write_file", map[string]any{"path": "hello.txt", "content": "from " + in.Name + "\n"})
			if out := call("exec", map[string]any{"command": "cat hello.txt /made"}); !strings.Contains(out, "from "+in.Name+"\nmade") {
				t.Fatalf("exec = %s", out)
			}
			// It runs there and not in this computer's own Docker.
			there, _ := exec.Command("docker", "-H", "unix://"+socket, "ps", "--format", "{{.Names}}").Output()
			here, _ := exec.Command("docker", "ps", "--format", "{{.Names}}").Output()
			if !strings.Contains(string(there), box.ID) || strings.Contains(string(here), box.ID) {
				t.Fatalf("there: %s\nhere: %s", there, here)
			}
			// A port inside opens on this computer, wherever the container is.
			call("exec", map[string]any{"command": "(echo 'printf \"hi from %s\" \"$0\"' > /tmp/s; nc -lk -p 8123 -e sh /tmp/s) >/dev/null 2>&1 &"})
			port, err := app.OpenPort(ctx, box.ID, 8123)
			if err != nil {
				t.Fatal(err)
			}
			conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port.Local)))
			if err != nil {
				t.Fatal(err)
			}
			_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
			got := make([]byte, 7)
			if _, err := io.ReadFull(conn, got); string(got) != "hi from" {
				t.Fatalf("port answered %q, %v", got, err)
			}
			_ = conn.Close()
			if u, err := app.Usage(ctx); err != nil || u.Templates[tpl.ID] == 0 {
				t.Fatalf("usage = %+v, %v", u, err)
			}

			if in.Name == "over tcp" {
				off()
				offline(t, app, host.ID, box.ID)
				return
			}
			if err := app.DeleteHost(ctx, host.ID, false); err == nil {
				t.Fatal("a host with a container on it was removed")
			}
			if err := app.DeleteContainer(ctx, box.ID, false); err != nil {
				t.Fatal(err)
			}
			if err := app.DeleteTemplate(ctx, tpl.ID); err != nil {
				t.Fatal(err)
			}
			if err := app.DeleteHost(ctx, host.ID, false); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// offline is a host that went away with a container on it: it is said so,
// it slows nothing down, and it can be taken off the list.
func offline(t *testing.T, app *appdocker.App, host, box string) {
	ctx := t.Context()
	st, err := app.HostStatus(ctx, host)
	if err != nil || st.State != dservice.DockerStopped || st.Message == "" {
		t.Fatalf("status = %+v, %v", st, err)
	}
	began := time.Now()
	list, err := app.Containers(ctx)
	if err != nil || len(list) != 1 || list[0].State != appdocker.ContainerUnknown {
		t.Fatalf("containers = %+v, %v", list, err)
	}
	if took := time.Since(began); took > 4*time.Second {
		t.Fatalf("the list took %s", took)
	}
	if err := app.DeleteHost(ctx, host, true); err != nil {
		t.Fatal(err)
	}
	templates, err := app.Templates(ctx)
	if err != nil || len(templates) != 1 || templates[0].HostID != "" || templates[0].State != appdocker.TemplateUnbuilt {
		t.Fatalf("templates = %+v, %v", templates, err)
	}
	if _, err := app.Container(ctx, box); err == nil {
		t.Fatal("a container of the removed host is still listed")
	}
}
