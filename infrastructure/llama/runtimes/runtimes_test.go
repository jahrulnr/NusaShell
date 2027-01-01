package runtimes

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// release is a stand-in for the project's release pages.
type release struct {
	tag    string
	files  map[string][]byte
	badSum bool
	api    int
	page   string // the release page, %s for the checksum of each file
}

func (rel *release) serve(t *testing.T) *Runtimes {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in program is a shell script")
	}
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	mux.HandleFunc("/web/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/web/releases/tag/v1.3.0", http.StatusFound)
	})
	mux.HandleFunc("/web/releases/latest/download/nightly-tag.txt", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(rel.tag + "\n"))
	})
	mux.HandleFunc("/api/releases/tags/"+rel.tag, func(w http.ResponseWriter, _ *http.Request) {
		if rel.api != 0 {
			w.WriteHeader(rel.api)
			return
		}
		type asset struct {
			Name   string `json:"name"`
			Size   int    `json:"size"`
			Digest string `json:"digest"`
		}
		var out struct {
			Assets []asset `json:"assets"`
		}
		for name, data := range rel.files {
			sum := sha256.Sum256(data)
			if rel.badSum {
				sum[0]++
			}
			out.Assets = append(out.Assets, asset{name, len(data), "sha256:" + hex.EncodeToString(sum[:])})
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("/web/releases/expanded_assets/"+rel.tag, func(w http.ResponseWriter, _ *http.Request) {
		if rel.page == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		for name, data := range rel.files {
			sum := sha256.Sum256(data)
			fmt.Fprintf(w, `<li><a href="/web/releases/download/%s/%s" rel="nofollow">%s</a> `+rel.page+"</li>\n", rel.tag, name, name, hex.EncodeToString(sum[:]))
		}
	})
	mux.HandleFunc("/web/releases/download/"+rel.tag+"/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(rel.files[filepath.Base(r.URL.Path)])
	})
	rt := New(t.TempDir())
	rt.web, rt.api = srv.URL+"/web", srv.URL+"/api"
	rt.lookPath = func() string { return "" }
	return rt
}

func program(t *testing.T, tag, script string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := "#!/bin/sh\n" + script
	_ = tw.WriteHeader(&tar.Header{Name: "llama-" + tag + "/llama-server", Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg})
	_, _ = tw.Write([]byte(body))
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

// assetName is the processor build's file here.
func assetName(t *testing.T, tag string) (string, dservice.LlamaBuild) {
	builds := dservice.LlamaBuildsFor(runtime.GOOS, runtime.GOARCH)
	if len(builds) == 0 {
		t.Skip("no official build for this platform")
	}
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[runtime.GOARCH]
	if runtime.GOOS == "darwin" {
		return "llama-" + tag + "-bin-macos-" + arch + ".tar.gz", builds[0]
	}
	return "llama-" + tag + "-bin-ubuntu-" + arch + ".tar.gz", builds[0]
}

const starts = `echo "version: 1.3.0 (build 13865, commit f1abd29bc)"`

func quiet(dservice.LlamaProgress) {}

func TestInstallStartsTheBuildBeforeUsingIt(t *testing.T) {
	name, build := assetName(t, "b13865")
	rel := &release{tag: "b13865", files: map[string][]byte{name: program(t, "b13865", starts)}}
	rt := rel.serve(t)
	var phases []string
	got, err := rt.Install(context.Background(), build, "", "", func(p dservice.LlamaProgress) {
		if len(phases) == 0 || phases[len(phases)-1] != p.Phase {
			phases = append(phases, p.Phase)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != "1.3.0" || got.Tag != "b13865" || got.Commit != "f1abd29bc" || !got.Usable() {
		t.Fatalf("installed = %+v", got)
	}
	if s := strings.Join(phases, " "); s != "prepare download verify extract check" {
		t.Fatalf("phases = %s", s)
	}
	active, ok := rt.Active()
	if !ok || active.ID != got.ID || !active.Usable() {
		t.Fatalf("active = %+v %v", active, ok)
	}

	// A newer build that does not start here leaves the working one in use.
	rel.files = map[string][]byte{name: program(t, "b13865", "echo broken >&2; exit 3")}
	if _, err := rt.Install(context.Background(), build, "", "", quiet); apperror.As(err).StatusCode() != 409 || !strings.Contains(apperror.As(err).Error(), "broken") {
		t.Fatalf("a build that does not start = %v", err)
	}
	if active, ok := rt.Active(); !ok || !active.Usable() {
		t.Fatalf("the working build was lost: %+v", active)
	}
	if left, _ := filepath.Glob(filepath.Join(rt.versions(), ".stage-*")); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
	if err := rt.Remove(got.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := rt.Active(); ok {
		t.Fatal("a removed build is still active")
	}
}

func TestInstallRefusals(t *testing.T) {
	name, build := assetName(t, "b13865")
	good := map[string][]byte{name: program(t, "b13865", starts)}
	for label, c := range map[string]struct {
		rel  *release
		code int
	}{
		"wrong checksum": {&release{tag: "b13865", files: good, badSum: true}, 502},
		"rate limited":   {&release{tag: "b13865", files: good, api: 403}, 429},
		"no such build":  {&release{tag: "b13865", files: map[string][]byte{"other.zip": nil}}, 409},
	} {
		rt := c.rel.serve(t)
		if _, err := rt.Install(context.Background(), build, "", "", quiet); err == nil || apperror.As(err).StatusCode() != c.code {
			t.Errorf("%s: %v", label, err)
		}
		if _, ok := rt.Active(); ok {
			t.Errorf("%s left a build in use", label)
		}
	}
}

// GitHub's programming interface counts requests by network address; the
// release page answers when that count is used up.
func TestInstallGoesByThePageWhenGitHubIsBusy(t *testing.T) {
	name, build := assetName(t, "b13865")
	data := program(t, "b13865", starts)
	rel := &release{tag: "b13865", files: map[string][]byte{name: data}, api: 403, page: "<span>sha256:%s</span>"}
	var total int64
	got, err := rel.serve(t).Install(context.Background(), build, "", "", func(p dservice.LlamaProgress) { total = max(total, p.Total) })
	if err != nil || !got.Usable() {
		t.Fatalf("%+v, %v", got, err)
	}
	if total != int64(len(data)) {
		t.Errorf("the download's size reads %d, want %d", total, len(data))
	}
	rel.page = "no checksum here %.0s"
	if _, err := rel.serve(t).Install(context.Background(), build, "", "", quiet); err == nil || !strings.Contains(err.Error(), "no checksum") {
		t.Fatalf("a file without a checksum: %v", err)
	}
}

// A graphics build that finds no card is refused, so the caller can take the
// processor build instead.
func TestGraphicsBuildNeedsADevice(t *testing.T) {
	name, _ := assetName(t, "b13865")
	if runtime.GOOS != "linux" {
		t.Skip("the Vulkan build is offered on Linux and Windows")
	}
	name = strings.Replace(name, "ubuntu-", "ubuntu-vulkan-", 1)
	rel := &release{tag: "b13865", files: map[string][]byte{name: program(t, "b13865", "echo 'Available devices:'; echo '  (none)'")}}
	rt := rel.serve(t)
	if _, err := rt.Install(context.Background(), dservice.LlamaBuildVulkan, "", "", quiet); !errors.Is(err, ErrNoDevice) {
		t.Fatalf("err = %v", err)
	}
	if !HasDevice("Available devices:\n  Vulkan0: AMD Radeon (8192 MiB, 8000 MiB free)\n") {
		t.Fatal("a listed card was missed")
	}
}

func TestRefsAreChecked(t *testing.T) {
	for ref, want := range map[string]bool{
		"master": true, "b13865": true, "pull/31150/head": true, "feature/x.y": true,
		"--upload-pack=touch x": false, "-b": false, "a..b": false, "": false, "a b": false,
	} {
		if ValidRef(ref) != want {
			t.Errorf("ValidRef(%q) = %v", ref, !want)
		}
	}
}

func TestBuildOutput(t *testing.T) {
	if a, b, ok := buildProgress("[ 45%] Building CXX object"); !ok || a != 45 || b != 100 {
		t.Error("make progress was not read")
	}
	if a, b, ok := buildProgress("[12/300] Building"); !ok || a != 12 || b != 300 {
		t.Error("ninja progress was not read")
	}
	for line, want := range map[string]bool{"  ggml-cpu.cpp": true, "  llama-vocab.cpp\r": true, "  Building Custom Rule D:/x/CMakeLists.txt": false, "D:\\x\\a.cpp(3,1): warning C4244: x": false} {
		if sourceLine.MatchString(line) != want {
			t.Errorf("%q counts as a file: %v", line, !want)
		}
	}
	log := "[1/2] x\n/src/a.cpp:3:1: error: unknown type name 'x'\nninja: build stopped: subcommand failed."
	if got := firstError(log); got != "/src/a.cpp:3:1: error: unknown type name 'x'" {
		t.Errorf("cause = %q", got)
	}
}

// TestRealRelease installs the real thing. CI runs it on every system; it
// needs the internet.
func TestRealRelease(t *testing.T) {
	if os.Getenv("NUSASHELL_LLAMA_REAL") == "" {
		t.Skip("set NUSASHELL_LLAMA_REAL=1 to download llama.cpp")
	}
	rt := New(t.TempDir())
	build := dservice.LlamaBuildsFor(runtime.GOOS, runtime.GOARCH)[0]
	got, err := rt.Install(context.Background(), build, "", "", quiet)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("installed %+v", got)
	if active, ok := rt.Active(); !ok || !active.Usable() || active.Version == "" {
		t.Fatalf("active = %+v", active)
	}
}

// TestRealReleasePage holds the page against the interface it stands in for.
func TestRealReleasePage(t *testing.T) {
	if os.Getenv("NUSASHELL_LLAMA_REAL") == "" {
		t.Skip("set NUSASHELL_LLAMA_REAL=1 to ask GitHub")
	}
	rt := New(t.TempDir())
	page, err := rt.pageAssets(context.Background(), "b13865")
	if err != nil || len(page) < 10 {
		t.Fatalf("%d files, %v", len(page), err)
	}
	sums := map[string]string{}
	for _, a := range page {
		if a.SHA256 == "" {
			t.Errorf("no checksum for %s", a.Name)
		}
		sums[a.Name] = a.SHA256
	}
	if a := rt.sized(context.Background(), page[0]); a.Size < 1<<20 {
		t.Errorf("%s is %d bytes", a.Name, a.Size)
	}
	listed, err := rt.assets(context.Background(), "b13865")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range listed {
		if sums[a.Name] != a.SHA256 {
			t.Errorf("%s: %q on the page, %q listed", a.Name, sums[a.Name], a.SHA256)
		}
	}
}

// TestRealSourceBuild compiles llama.cpp.
func TestRealSourceBuild(t *testing.T) {
	if os.Getenv("NUSASHELL_LLAMA_BUILD") == "" {
		t.Skip("set NUSASHELL_LLAMA_BUILD=1 to compile llama.cpp")
	}
	rt := New(t.TempDir())
	rt.lookPath = func() string { return "" }
	last, files := int64(0), ""
	got, err := rt.BuildFromGit(context.Background(), os.Getenv("NUSASHELL_LLAMA_REF"), dservice.LlamaBuildCPU, func(p dservice.LlamaProgress) {
		if p.Phase != dservice.LlamaPhaseBuild {
			t.Logf("%+v", p)
		}
		last = max(last, p.Done)
		if strings.HasPrefix(p.Message, "Compiled ") {
			files = p.Message
		}
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, BuildLog(err))
	}
	if !got.Usable() || got.Commit == "" || (last == 0 && files == "") {
		t.Fatalf("built %+v (last progress %d %q)", got, last, files)
	}
}
