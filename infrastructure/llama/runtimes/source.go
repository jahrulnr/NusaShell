package runtimes

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/llama/proc"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// sourceRoom is the disk a source tree with its build takes.
const sourceRoom = 4 << 30

var gitRef = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,199}$`)

// ValidRef reports a branch, tag, commit, or pull request reference that is
// safe to hand to git.
func ValidRef(ref string) bool {
	return gitRef.MatchString(ref) && !strings.Contains(ref, "..") && !strings.HasSuffix(ref, ".lock")
}

// Toolchain looks for what a build needs. It installs nothing: each missing
// tool is named with the way to get it on this system.
func (r *Runtimes) Toolchain(ctx context.Context) dservice.LlamaToolchain {
	var out dservice.LlamaToolchain
	have := func(name string, ok bool, hint string) {
		if ok {
			out.Found = append(out.Found, name)
		} else {
			out.Missing = append(out.Missing, dservice.LlamaMissingTool{Name: name, Hint: hint})
		}
	}
	found := func(program string) bool { _, err := system.LookPath(program); return err == nil }
	switch runtime.GOOS {
	case "windows":
		have("Git", found("git"), "winget install Git.Git")
		have("CMake", found("cmake"), "winget install Kitware.CMake")
		have("Visual Studio C++ tools", visualStudio(ctx) || found("cl"),
			"Install Build Tools for Visual Studio and select “Desktop development with C++”.")
	case "darwin":
		_, err := output(ctx, "/usr/bin/xcode-select", "-p")
		have("Git and a C++ compiler", err == nil, "xcode-select --install")
		have("CMake", found("cmake"), "brew install cmake")
	default:
		have("Git", found("git"), packageHint("git"))
		have("CMake", found("cmake"), packageHint("cmake"))
		have("A C++ compiler", found("c++") || found("g++") || found("clang++"), packageHint("g++"))
		have("Make or Ninja", found("make") || found("ninja"), packageHint("make"))
	}
	out.Ready = len(out.Missing) == 0
	return out
}

// packageHint is the install command of this Linux's package manager.
func packageHint(tool string) string {
	for _, m := range []struct{ program, install, compiler string }{
		{"apt-get", "sudo apt install ", "g++"},
		{"dnf", "sudo dnf install ", "gcc-c++"},
		{"pacman", "sudo pacman -S ", "gcc"},
		{"zypper", "sudo zypper install ", "gcc-c++"},
		{"apk", "sudo apk add ", "g++"},
	} {
		if _, err := system.LookPath(m.program); err == nil {
			if tool == "g++" {
				tool = m.compiler
			}
			return m.install + tool
		}
	}
	return "Install " + tool + " with this system's package manager."
}

// visualStudio asks Microsoft's own locator for a C++ compiler.
func visualStudio(ctx context.Context) bool {
	locator := filepath.Join(os.Getenv("ProgramFiles(x86)"), "Microsoft Visual Studio", "Installer", "vswhere.exe")
	text, err := output(ctx, locator, "-latest", "-products", "*",
		"-requiresAny", "-requires", "Microsoft.VisualStudio.Component.VC.Tools.x86.x64",
		"-requires", "Microsoft.VisualStudio.Component.VC.Tools.ARM64", "-property", "installationPath")
	return err == nil && strings.TrimSpace(text) != ""
}

func output(ctx context.Context, program string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.Command(program, args...)
	var out strings.Builder
	cmd.Stdout = &out
	err := proc.Run(ctx, cmd)
	return out.String(), err
}

// BuildFromGit implements the port. The source tree stays, so the next build
// fetches and compiles only what changed.
func (r *Runtimes) BuildFromGit(ctx context.Context, ref string, build dservice.LlamaBuild, report func(dservice.LlamaProgress)) (dservice.LlamaInstalledRuntime, error) {
	var none dservice.LlamaInstalledRuntime
	ref = strings.TrimSpace(ref)
	if ref == "" {
		ref = "master"
	}
	if !ValidRef(ref) {
		return none, apperror.New(400, "Enter a branch, a tag such as b13865, a full commit, or pull/123/head.", nil)
	}
	report(dservice.LlamaProgress{Phase: dservice.LlamaPhasePrepare})
	tools := r.Toolchain(ctx)
	if !tools.Ready {
		var names []string
		for _, m := range tools.Missing {
			names = append(names, m.Name)
		}
		return none, apperror.NewCoded(412, "llama_toolchain_missing", "Building needs "+strings.Join(names, ", ")+" on this computer.", nil)
	}
	if err := r.room(sourceRoom); err != nil {
		return none, err
	}
	src := filepath.Join(r.dir, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		return none, err
	}
	report(dservice.LlamaProgress{Phase: dservice.LlamaPhaseFetch, Message: ref})
	git := func(args ...string) error {
		_, err := r.step(ctx, src, "git", args, nil)
		return err
	}
	if _, err := os.Stat(filepath.Join(src, ".git")); err != nil {
		if err := git("init", "--quiet"); err != nil {
			return none, buildProblem(ctx, "git", err)
		}
	}
	// The address goes on each fetch instead of into the tree's settings, so
	// a tree left by an older version of this app cannot point elsewhere.
	if err := git("-c", "protocol.version=2", "fetch", "--depth", "1", "--force", "--no-tags", r.web+".git", ref); err != nil {
		if ctx.Err() != nil {
			return none, ctx.Err()
		}
		return none, apperror.NewCoded(409, "llama_ref_unavailable", "git could not fetch “"+ref+"” from llama.cpp: "+lastOf(err)+".", err)
	}
	if err := git("checkout", "--force", "--quiet", "--detach", "FETCH_HEAD"); err != nil {
		return none, buildProblem(ctx, "git", err)
	}
	commit, err := r.step(ctx, src, "git", []string{"rev-parse", "--short=9", "HEAD"}, nil)
	if err != nil {
		return none, buildProblem(ctx, "git", err)
	}
	commit = strings.TrimSpace(commit)

	// One folder per kind of build: changing the graphics option inside a
	// finished tree leaves stale parts behind.
	out := filepath.Join(src, "build-nusashell-"+string(build))
	args := []string{
		"-S", src, "-B", out, "-DCMAKE_BUILD_TYPE=Release", "-DBUILD_SHARED_LIBS=OFF",
		"-DLLAMA_BUILD_TESTS=OFF", "-DLLAMA_BUILD_EXAMPLES=OFF", "-DLLAMA_BUILD_APP=OFF",
		"-DLLAMA_BUILD_UI=OFF", "-DLLAMA_USE_PREBUILT_UI=OFF", "-DLLAMA_OPENSSL=OFF",
	}
	switch build {
	case dservice.LlamaBuildCUDA:
		args = append(args, "-DGGML_CUDA=ON")
	case dservice.LlamaBuildVulkan:
		args = append(args, "-DGGML_VULKAN=ON")
	}
	report(dservice.LlamaProgress{Phase: dservice.LlamaPhaseBuild, Message: "Setting up"})
	if _, err := r.step(ctx, src, "cmake", args, nil); err != nil {
		// A tree set up by another compiler or an older CMake refuses to be
		// set up again; a fresh one settles it.
		_ = removeAll(out)
		if _, err := r.step(ctx, src, "cmake", args, nil); err != nil {
			return none, buildProblem(ctx, "cmake", err)
		}
	}
	jobs := buildJobs()
	files := 0
	_, err = r.step(ctx, src, "cmake", []string{"--build", out, "--config", "Release", "--target", "llama-server", "--parallel", strconv.Itoa(jobs)}, func(line string) {
		if done, total, ok := buildProgress(line); ok {
			report(dservice.LlamaProgress{Phase: dservice.LlamaPhaseBuild, Done: done, Total: total})
		} else if sourceLine.MatchString(line) {
			files++
			report(dservice.LlamaProgress{Phase: dservice.LlamaPhaseBuild, Message: fmt.Sprintf("Compiled %d files", files)})
		}
	})
	if err != nil {
		return none, buildProblem(ctx, "compiler", err)
	}
	program := ""
	for _, p := range []string{filepath.Join(out, "bin", ServerName()), filepath.Join(out, "bin", "Release", ServerName())} {
		if _, err := os.Stat(p); err == nil {
			program = p
			break
		}
	}
	if program == "" {
		return none, errors.New("the build finished without a " + ServerName())
	}
	if err := os.MkdirAll(r.versions(), 0o755); err != nil {
		return none, err
	}
	stage, err := os.MkdirTemp(r.versions(), ".stage-*")
	if err != nil {
		return none, err
	}
	defer os.RemoveAll(stage)
	tree := filepath.Join(stage, "tree")
	if err := os.Mkdir(tree, 0o755); err != nil {
		return none, err
	}
	// A Metal build carries its shaders beside the program.
	parts, _ := filepath.Glob(filepath.Join(filepath.Dir(program), "*.metal"))
	libs, _ := filepath.Glob(filepath.Join(filepath.Dir(program), "*.metallib"))
	for _, p := range append(append(parts, libs...), program) {
		if err := copyFile(p, filepath.Join(tree, filepath.Base(p))); err != nil {
			return none, err
		}
	}
	rec := record{Build: dservice.LlamaBuildSource, Tag: ref, Commit: commit, InstalledAt: time.Now().UTC()}
	return r.adopt(ctx, tree, "git-"+commit+"-"+string(build), rec, report)
}

// buildJobs bounds the compilers running at once: each can take two
// gigabytes, and a build must not push the owner's apps out of memory.
func buildJobs() int {
	jobs := max(1, runtime.NumCPU()-1)
	if free := system.AvailableMemoryBytes(); free > 0 {
		jobs = min(jobs, max(1, int(free/(2<<30))))
	}
	return jobs
}

var (
	makeProgress  = regexp.MustCompile(`^\[\s*(\d+)%\]`)
	ninjaProgress = regexp.MustCompile(`^\[(\d+)/(\d+)\]`)
	// sourceLine is how Visual Studio tells each file it compiles: the bare
	// name. It gives no total.
	sourceLine = regexp.MustCompile(`^\s*[\w.+-]+\.(?:c|cc|cpp|cxx)\s*$`)
)

func buildProgress(line string) (done, total int64, ok bool) {
	if m := makeProgress.FindStringSubmatch(line); m != nil {
		n, _ := strconv.ParseInt(m[1], 10, 64)
		return n, 100, true
	}
	if m := ninjaProgress.FindStringSubmatch(line); m != nil {
		a, _ := strconv.ParseInt(m[1], 10, 64)
		b, _ := strconv.ParseInt(m[2], 10, 64)
		return a, b, b > 0
	}
	return 0, 0, false
}

// stepError is a failed command with the end of what it printed.
type stepError struct {
	err  error
	tail string
}

func (e *stepError) Error() string { return e.err.Error() + "\n" + e.tail }
func (e *stepError) Unwrap() error { return e.err }

// BuildLog is the output of a build that failed, "" for any other error.
func BuildLog(err error) string {
	if s, ok := errors.AsType[*stepError](err); ok {
		return s.tail
	}
	return ""
}

func lastOf(err error) string {
	line := system.LastLine(BuildLog(err))
	return strings.TrimRight(strings.TrimPrefix(line, "fatal: "), ".")
}

func buildProblem(ctx context.Context, what string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return apperror.NewCoded(409, "llama_build_failed", "The build stopped at "+what+": "+firstError(BuildLog(err))+".", err)
}

var errorLine = regexp.MustCompile(`(?im)^.*\b(?:error|fatal)\b[: ].*$`)

// firstError picks the line that names the cause, which a build prints long
// before its last one.
func firstError(log string) string {
	if line := errorLine.FindString(log); line != "" {
		return strings.TrimRight(system.OneLine(line), ".")
	}
	return strings.TrimRight(system.LastLine(log), ".")
}

// step runs one command of the build in dir, passing each line on.
func (r *Runtimes) step(ctx context.Context, dir, program string, args []string, line func(string)) (string, error) {
	path, err := system.LookPath(program)
	if err != nil {
		return "", &stepError{err: err, tail: program + " was not found"}
	}
	cmd := exec.Command(path, args...)
	cmd.Dir = dir
	cmd.Env = append(system.LoginEnviron(os.Environ()), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	t := &tail{max: 64 << 10}
	var wg sync.WaitGroup
	wg.Go(func() {
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64<<10), 4<<20)
		for sc.Scan() {
			t.add(sc.Text())
			if line != nil {
				line(sc.Text())
			}
		}
		_, _ = io.Copy(io.Discard, pr)
	})
	err = proc.Run(ctx, cmd)
	pw.Close()
	wg.Wait()
	if err != nil {
		return "", &stepError{err: fmt.Errorf("%s: %w", program, err), tail: t.String()}
	}
	return t.String(), nil
}

// tail keeps the end of a long output.
type tail struct {
	max   int
	size  int
	lines []string
}

func (t *tail) add(line string) {
	t.lines = append(t.lines, line)
	t.size += len(line) + 1
	for t.size > t.max && len(t.lines) > 1 {
		t.size -= len(t.lines[0]) + 1
		t.lines = t.lines[1:]
	}
}

func (t *tail) String() string { return strings.Join(t.lines, "\n") }

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}
