package reporemoteworkspace

import (
	"encoding/base64"
	"strings"
	"testing"
	"unicode/utf16"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// windowsRemote speaks the Windows dialect without a connection: the path
// methods that need no connect read the flag alone.
func windowsRemote() Remote {
	return Remote{Windows: func() bool { return true }}
}

func TestCheckRootWindowsForms(t *testing.T) {
	r := Remote{}
	for _, tc := range []struct{ in, want string }{
		{`C:\Users\Administrator`, `C:\Users\Administrator`},
		{`C:/Users/x/`, `C:\Users\x`},
		{`c:\a\..\b`, `C:\b`},
		{`C:\`, `C:\`},
		{`~\code`, `~\code`},
		{"/srv/app", "/srv/app"},
		{"~/x", "~/x"},
	} {
		got, err := r.CheckRoot(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("CheckRoot(%q) = %q %v, want %q", tc.in, got, err, tc.want)
		}
	}
	for _, in := range []string{`C:relative`, `\\server\share`, "rel/x"} {
		if _, err := r.CheckRoot(in); err == nil {
			t.Errorf("CheckRoot(%q) accepted", in)
		}
	}
}

func TestWindowsPathDialect(t *testing.T) {
	p := windowsRemote().Paths()
	for _, tc := range []struct{ got, want string }{
		{p.Join(`C:\w`, `src\m.go`), `C:\w\src\m.go`},
		{p.Join(`C:\a\docs`, `../x.png`), `C:\a\x.png`},
		{p.Join(`C:\a\docs`, `..\x.png`), `C:\a\x.png`},
		{p.Join(`C:\a`, `b\..\c`), `C:\a\c`},
		{p.Dir(`C:\`), `C:\`},
		{p.Dir(`C:\a\b`), `C:\a`},
		{p.Dir(`C:\a`), `C:\`},
		{p.Base(`C:\x\file.png`), "file.png"},
		{p.Clean(`C:\a\..\b`), `C:\b`},
		{p.Clean(`src\m.go`), "src/m.go"},
		{p.Join("src", "a.go"), "src/a.go"},
		{p.ToSlash(`C:\x\y`), "C:/x/y"},
	} {
		if tc.got != tc.want {
			t.Errorf("got %q, want %q", tc.got, tc.want)
		}
	}
	if rel, ok := p.Rel(`C:\Users\X`, `c:\users\x\Src\A.go`); !ok || rel != "Src/A.go" {
		t.Errorf("Rel = %q %v, want Src/A.go true", rel, ok)
	}
	if rel, ok := p.Rel(`C:\Users\X`, `C:\Users\X`); !ok || rel != "." {
		t.Errorf("Rel same = %q %v", rel, ok)
	}
	if _, ok := p.Rel(`C:\Users\X`, `D:\other\f`); ok {
		t.Error("Rel across drives")
	}
	for _, s := range []string{`C:\x`, `C:/x`, "/C:/x", "/srv/app"} {
		if !p.IsAbs(s) {
			t.Errorf("IsAbs(%q) = false", s)
		}
	}
	if p.IsAbs("rel/x") {
		t.Error("IsAbs(rel/x)")
	}
}

// encodedLen is the -EncodedCommand payload size of a fixed script: the
// exec channel refuses absurdly long commands, and every script this
// package sends must fit.
func encodedLen(script string) int {
	u := utf16.Encode([]rune(script))
	return len("powershell -NoProfile -NonInteractive -EncodedCommand ") +
		len(base64.StdEncoding.EncodeToString(func() []byte {
			b := make([]byte, 2*len(u))
			for i, c := range u {
				b[2*i], b[2*i+1] = byte(c), byte(c>>8)
			}
			return b
		}()))
}

func TestFixedScriptsFitEncodedCommand(t *testing.T) {
	for name, script := range map[string]string{
		"list":       windowsListScript,
		"candidates": windowsCandidatesScript,
	} {
		if n := encodedLen(script); n >= 8000 {
			t.Errorf("%s script encodes to %d chars", name, n)
		}
	}
	// The dependency-dir list reaches the walk through the script itself;
	// it must stay in step with the shared discovery skip names.
	for _, dir := range dservice.DiscoverySkipDirNames() {
		if !strings.Contains(windowsListScript, "'"+dir+"'") {
			t.Errorf("windowsListScript does not skip %s", dir)
		}
	}
}
