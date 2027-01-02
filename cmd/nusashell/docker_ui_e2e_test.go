package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	appdocker "github.com/jahrulnr/nusashell/application/docker"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	servicedocker "github.com/jahrulnr/nusashell/infrastructure/service/docker"
)

// uiPage is a real browser on the real server. NUSASHELL_PICTURES names a
// folder for what it sees, and makes a missing browser a failure.
type uiPage struct {
	t        *testing.T
	ctx      context.Context
	pictures string

	mu     sync.Mutex
	failed []string // what the page could not fetch
}

func newUIPage(t *testing.T, browser, url string) *uiPage {
	t.Helper()
	p := &uiPage{t: t, pictures: os.Getenv("NUSASHELL_PICTURES")}
	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.ExecPath(browser), chromedp.NoSandbox,
		chromedp.UserDataDir(t.TempDir()), chromedp.Flag("hide-scrollbars", false))
	alloc, stop := chromedp.NewExecAllocator(t.Context(), opts...)
	t.Cleanup(stop)
	ctx, closePage := chromedp.NewContext(alloc)
	t.Cleanup(closePage)
	p.ctx = ctx
	_ = chromedp.Listen(ctx, func(ev any) {
		if e, ok := ev.(*network.EventLoadingFailed); ok {
			p.mu.Lock()
			p.failed = append(p.failed, e.ErrorText)
			p.mu.Unlock()
		}
	})
	p.size(1280, 860, 1)
	p.theme("dark")
	p.do(chromedp.Navigate(url))
	return p
}

func (p *uiPage) do(actions ...chromedp.Action[chromedp.Void]) {
	p.t.Helper()
	for _, a := range actions {
		if _, err := chromedp.Run(p.ctx, a); err != nil {
			p.t.Fatal(err)
		}
	}
}

func command[P any](method cdp.Command[P, cdp.Empty], params P) chromedp.Action[chromedp.Void] {
	return chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		_, err := cdp.Call(ctx, t, method, params)
		return err
	})
}

func (p *uiPage) size(w, h int64, scale float64) {
	p.t.Helper()
	p.do(command(emulation.SetDeviceMetricsOverride, emulation.SetDeviceMetricsOverrideParams{Width: w, Height: h, DeviceScaleFactor: scale}))
}

func (p *uiPage) theme(name string) {
	p.t.Helper()
	p.do(command(emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: name}}}))
}

// picture checks that the page fits its window, and keeps what it shows now.
func (p *uiPage) picture(name string) {
	p.t.Helper()
	wide, err := chromedp.Run(p.ctx, chromedp.Evaluate[[]string](`[...document.querySelectorAll('main *, dialog[open] *')].filter((el) => {
		const r = el.getBoundingClientRect();
		if (!r.width || !el.checkVisibility() || r.right <= innerWidth + 1) return false;
		for (let up = el.parentElement; up; up = up.parentElement) if (getComputedStyle(up).overflowX !== 'visible') return false;
		return true;
	}).map((el) => el.outerHTML.slice(0, 160))`))
	if err != nil || len(wide) > 0 {
		p.t.Errorf("%s: wider than the window: %q, %v", name, wide, err)
	}
	if p.pictures == "" {
		return
	}
	time.Sleep(400 * time.Millisecond)
	png, err := chromedp.Run(p.ctx, chromedp.CaptureScreenshot())
	if err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.pictures, name+".png"), png, 0o644); err != nil {
		p.t.Fatal(err)
	}
}

func (p *uiPage) text() string {
	s, _ := chromedp.Run(p.ctx, chromedp.Evaluate[string](`document.body.innerText`))
	return s
}

// see waits for words on the page.
func (p *uiPage) see(words string) {
	p.t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for !strings.Contains(p.text(), words) {
		if time.Now().After(deadline) {
			p.picture("failed")
			p.mu.Lock()
			defer p.mu.Unlock()
			p.t.Fatalf("%q never showed; failed requests: %v; the page says:\n%s", words, p.failed, p.text())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// seeOnly waits until words are all the page says.
func (p *uiPage) seeOnly(words string) {
	p.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); strings.TrimSpace(p.text()) != words; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			p.t.Fatalf("the page says more than %q:\n%s", words, p.text())
		}
	}
}

// place answers where the last visible control with that name is, nil for
// none: the last one is the topmost dialog's.
func (p *uiPage) place(name string) []float64 {
	at, _ := chromedp.Run(p.ctx, chromedp.Evaluate[[]float64](fmt.Sprintf(`(() => {
		const want = %q;
		const all = [...document.querySelectorAll('button, a, [role="tab"], .ss-main, .ss-option')].filter((el) => {
			const label = el.getAttribute('aria-label') || el.textContent || '';
			return label.trim() === want || (el.matches('.ss-main') && label.includes(want)) || (want.endsWith('…') && label.startsWith(want.slice(0, -1)));
		});
		const el = all.filter((x) => x.checkVisibility() && !x.disabled).at(-1);
		if (!el) return null;
		el.scrollIntoView({ block: 'nearest' });
		const r = el.getBoundingClientRect();
		return [r.x + r.width / 2, r.y + r.height / 2];
	})()`, name)))
	return at
}

// click presses a control where a person would.
func (p *uiPage) click(name string) {
	p.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		if at := p.place(name); len(at) == 2 {
			// A list that just opened is still moving into place.
			time.Sleep(150 * time.Millisecond)
			if again := p.place(name); len(again) == 2 {
				at = again
			}
			p.do(chromedp.MouseClickXY(at[0], at[1]))
			return
		}
		if time.Now().After(deadline) {
			p.picture("failed")
			p.t.Fatalf("no control named %q; the page says:\n%s", name, p.text())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (p *uiPage) js(code string) {
	p.t.Helper()
	if _, err := chromedp.Run(p.ctx, chromedp.Evaluate[json.RawMessage](code+"; null")); err != nil {
		p.t.Fatal(err)
	}
}

func (p *uiPage) open(hash string) {
	p.t.Helper()
	p.js(fmt.Sprintf(`location.hash = %q`, hash))
}

func uiBrowser(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	if os.Getenv("NUSASHELL_PICTURES") != "" {
		t.Fatal("no Chrome or Chromium on this host")
	}
	t.Skip("no Chrome or Chromium on this host")
	return ""
}

// Docker makes a network for a container, and Chrome then drops what it is
// fetching. A page that lost a module that way starts again by itself.
func TestDockerNetworkDoesNotStopThePage(t *testing.T) {
	browser := uiBrowser(t)
	f := newServerFixture(t, quietScript)
	p := newUIPage(t, browser, f.url+"/#/settings/docker")
	p.see("Registries")
	p.do(command(network.SetCacheDisabled, network.SetCacheDisabledParams{CacheDisabled: true}),
		command(network.SetBlockedURLs, network.SetBlockedURLsParams{URLPatterns: []*network.BlockPattern{{URLPattern: "*://*:*/lib/docker.js", Block: true}}}))
	p.js(`location.reload()`)
	p.seeOnly("NusaShell")
	p.do(command(network.SetBlockedURLs, network.SetBlockedURLsParams{}))
	p.see("Registries")
}

// The setup card, on a computer that has no Docker to find.
func TestDockerSetupInTheUI(t *testing.T) {
	browser, path := uiBrowser(t), os.Getenv("PATH")
	tools := t.TempDir()
	for _, name := range []string{"sh", "uname", "id", "getent", "git"} {
		if path, err := exec.LookPath(name); err == nil {
			_ = os.Symlink(path, filepath.Join(tools, name))
		}
	}
	f := newServerFixture(t, quietScript)
	f.stop()
	t.Setenv("PATH", tools)
	t.Setenv("DOCKER_HOST", "unix://"+filepath.Join(tools, "none.sock"))
	f.start()
	t.Setenv("PATH", path)
	code, raw := f.apiGet("/api/docker")
	var st appdocker.Status
	if err := json.Unmarshal(raw, &st); err != nil || code != http.StatusOK || st.State == dservice.DockerReady || st.Setup == nil {
		t.Fatalf("GET /api/docker = %d %s", code, raw)
	}
	p := newUIPage(t, browser, f.url+"/#/settings/docker")
	p.see(st.Setup.Title)
	p.picture("setup")
	p.click("Installation guide")
	p.see("Install Docker on " + st.Guide.System)
	p.picture("guide")
}

// An owner makes a template and a container, sends a thread there, and sees
// its files, its Git, and its terminal: all in the container, nothing of it
// on this computer.
func TestDockerMachinesInTheUI(t *testing.T) {
	browser := uiBrowser(t)
	if st := servicedocker.New().Status(t.Context(), ""); st.State != dservice.DockerReady {
		if os.Getenv("NUSASHELL_DOCKER_TEST") != "" {
			t.Fatalf("Docker is %s: %s", st.State, st.Message)
		}
		t.Skipf("Docker is %s: %s", st.State, st.Message)
	}
	f := newServerFixture(t, func(_, text string, stage int, tools []string) scriptAnswer {
		if !strings.Contains(text, "landing page") {
			return scriptAnswer{content: "Landing page"}
		}
		switch stage {
		case 1:
			return scriptAnswer{toolCalls: []e2eCall{{"exec", `{"command":"git init -q . && git -c user.name=Ana -c user.email=ana@example.com commit -q --allow-empty -m Start && cat /etc/alpine-release && pwd"}`}}}
		case 2:
			return scriptAnswer{toolCalls: []e2eCall{{"write_file", `{"path":"index.html","content":"<h1>Hello</h1>\n"}`}}}
		}
		return scriptAnswer{content: "The page is in **index.html**, in this container's own folder."}
	})
	p := newUIPage(t, browser, f.url+"/#/settings/docker")
	p.see("No templates yet")
	p.picture("empty")
	p.click("New template")
	p.see("Ubuntu with Git")
	p.picture("starters")
	p.js(`[...document.querySelectorAll('dialog button')].find((b) => b.textContent.startsWith('General')).click()`)
	p.see("Create and build")
	p.picture("template")
	p.click("Close")

	for _, in := range []string{
		`{"name":"Web shop","dockerfile":"FROM alpine/git:latest\n","settings":{"folder":"/workspace","memoryMb":1024,"cpus":1,"internet":true}}`,
		`{"name":"Broken","dockerfile":"FROM alpine/git:latest\nRUN echo fetching && false\n","settings":{"folder":"/workspace","internet":false}}`,
	} {
		if code, raw := f.apiPost("/api/docker/templates", in); code != http.StatusCreated {
			t.Fatalf("POST template = %d %s", code, raw)
		}
	}
	p.see("Build failed")
	p.see("Ready")

	p.open("#/")
	p.click("Thread settings: …")
	p.click("m1")
	time.Sleep(300 * time.Millisecond)
	if p.place("Workspace") == nil {
		p.click("Thread settings: …")
	}
	p.click("Workspace")
	p.click("Runs on")
	p.picture("runs-on")
	p.click("New container from Web shop")
	p.see("cannot reach this computer")
	p.picture("container-picked")
	p.click("Close thread settings")
	p.do(chromedp.SendKeys(`textarea[aria-label="Message"]`, "Make a landing page"))
	p.click("Send")
	p.see("in this container's own folder.")
	p.click("Toggle right panel")
	p.click("Files")
	p.see("index.html")
	p.picture("thread-files")
	p.click("Git")
	p.see("index.html")
	p.picture("thread-git")
	p.click("Terminal")
	p.picture("thread-terminal")

	p.open("#/settings/docker")
	p.see("Web shop 1")
	p.see("Running")
	p.picture("page-dark")
	p.theme("light")
	p.picture("page-light")
	p.size(390, 844, 2)
	p.picture("page-phone")

	// Nothing the thread made is on this computer.
	_ = filepath.WalkDir(f.home, func(path string, _ os.DirEntry, _ error) error {
		if filepath.Base(path) == "index.html" {
			t.Errorf("the thread's file is on this computer: %s", path)
		}
		return nil
	})
	code, raw := f.apiGet("/api/docker/containers")
	var list struct{ Items []appdocker.ContainerView }
	if err := json.Unmarshal(raw, &list); err != nil || code != http.StatusOK || len(list.Items) != 1 || len(list.Items[0].Threads) != 1 {
		t.Fatalf("containers = %d %s", code, raw)
	}
	t.Cleanup(func() {
		for _, c := range list.Items {
			f.apiDelete("/api/docker/containers/" + c.ID)
		}
		code, raw := f.apiGet("/api/docker/templates")
		var templates struct{ Items []appdocker.TemplateView }
		if err := json.Unmarshal(raw, &templates); err != nil || code != http.StatusOK {
			t.Errorf("templates = %d %s", code, raw)
		}
		for _, x := range templates.Items {
			f.apiDelete("/api/docker/templates/" + x.ID)
		}
	})
}

// An owner adds a Docker at an address, is told what an unprotected one
// means, and puts a template on it.
func TestDockerHostsInTheUI(t *testing.T) {
	browser := uiBrowser(t)
	socket, _, _ := secondDocker(t)
	address, _ := plainTCP(t, socket)
	f := newServerFixture(t, func(_, _ string, _ int, _ []string) scriptAnswer { return scriptAnswer{content: "ok"} })
	p := newUIPage(t, browser, f.url+"/#/settings/docker")
	p.see("Only this computer")
	p.click("Add host")
	p.see("There is no SSH machine yet")
	p.picture("host-ssh")
	p.click("Connect through")
	p.click("An address")
	p.do(chromedp.SendKeys("#dh-name", "Home server"), chromedp.SendKeys("#dh-address", address))
	p.see("Without certificates, anyone")
	p.picture("host-address")
	p.click("Add host")
	p.see("tcp://" + address)
	p.see("processor")

	// One that is off, beside it.
	if code, raw := f.apiPost("/api/docker/hosts", `{"name":"Attic","address":"127.0.0.1:1"}`); code != http.StatusCreated {
		t.Fatalf("POST host = %d %s", code, raw)
	}
	p.see("Does not answer")
	p.click("New template")
	p.see("Ubuntu with Git")
	p.js(`[...document.querySelectorAll('dialog button')].find((b) => b.textContent.startsWith('Empty')).click()`)
	p.see("Create and build")
	p.do(chromedp.SendKeys("#dt-name", "Far"), chromedp.SendKeys("#dt-file", "FROM alpine/git:latest\n"))
	p.click("Runs on")
	p.click("Home server")
	p.picture("template-on-host")
	p.click("Create and build")
	p.see("on Home server")
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(200 * time.Millisecond) {
		_, raw := f.apiGet("/api/docker/templates")
		if strings.Contains(string(raw), `"state":"ready"`) {
			break
		}
		if strings.Contains(string(raw), `"phase":"failed"`) || time.Now().After(deadline) {
			t.Fatalf("templates = %s", raw)
		}
	}
	p.picture("hosts-dark")
	p.theme("light")
	p.picture("hosts-light")
	p.size(390, 844, 2)
	p.picture("hosts-phone")
}

func (f *serverFixture) apiDelete(path string) {
	f.t.Helper()
	req, err := http.NewRequest(http.MethodDelete, f.url+path, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("Origin", f.url)
	resp, err := f.client.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		f.t.Errorf("DELETE %s = %d", path, resp.StatusCode)
	}
}
