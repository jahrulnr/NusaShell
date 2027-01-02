package toolinstall

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

func host(goos string, have []string, files ...string) Host {
	return Host{GOOS: goos, Home: "/home/me", Getenv: func(string) string { return "" },
		LookPath: func(name string) (string, error) {
			for _, h := range have {
				if h == name {
					return "/bin/" + name, nil
				}
			}
			return "", errors.New("not found")
		},
		Exists: func(path string) bool {
			for _, f := range files {
				if f == path {
					return true
				}
			}
			return false
		}}
}

func line(p plan) string {
	var out []string
	for _, step := range p.steps {
		text := strings.Join(step.argv, " ")
		if step.script != nil {
			text += " <" + step.script.url + ">"
		}
		out = append(out, text)
	}
	return strings.Join(out, "\n")
}

func TestPlans(t *testing.T) {
	unix := []string{"bash", "sh", "curl"}
	nvm := filepath.Join("/home/me", ".nvm", "nvm.sh")
	moved := host("linux", unix, filepath.Join("/opt/nvm", "nvm.sh"))
	moved.Getenv = func(name string) string { return map[string]string{"NVM_DIR": "/opt/nvm"}[name] }
	for name, tc := range map[string]struct {
		host      Host
		tool      string
		installed bool
		can       bool
		has       []string
		hasNot    []string
	}{
		"a Node that is there stays": {host: host("linux", []string{"node", "npx"}), tool: "node", installed: true},
		"nvm and Node":               {host: host("linux", unix), tool: "node", can: true, has: []string{"nvm-sh/nvm/v0.42.0/install.sh", "nvm install --lts"}, hasNot: []string{"alias default", "nvm use"}},
		"an nvm that is there":       {host: host("darwin", unix, nvm), tool: "node", can: true, has: []string{"nvm install --lts"}, hasNot: []string{"install.sh"}},
		"an nvm somewhere else":      {host: moved, tool: "node"},
		"Alpine":                     {host: host("linux", unix, "/lib/ld-musl-*"), tool: "node"},
		"no downloader":              {host: host("linux", []string{"bash"}), tool: "node"},
		"Windows":                    {host: host("windows", []string{"winget"}), tool: "node", can: true, has: []string{"CoreyButler.NVMforWindows", "nvm install lts", "nvm use lts"}},
		"Windows with nvm":           {host: host("windows", []string{"nvm"}), tool: "node", can: true, hasNot: []string{"winget"}},
		"Windows without a way":      {host: host("windows", nil), tool: "node"},
		"uv":                         {host: host("linux", unix), tool: "uv", can: true, has: []string{"uv-installer.sh"}},
		"uv on Windows":              {host: host("windows", []string{"winget"}), tool: "uv", can: true, has: []string{"astral-sh.uv"}},
		"uv that is there":           {host: host("linux", []string{"uv", "uvx"}), tool: "uv", installed: true},
	} {
		t.Run(name, func(t *testing.T) {
			p, err := planFor(tc.host, tc.tool)
			if err != nil {
				t.Fatal(err)
			}
			if p.offer.Installed != tc.installed || p.offer.CanInstall != tc.can || (len(p.offer.Steps) > 0) != tc.can {
				t.Fatalf("offer = %+v", p.offer)
			}
			if !tc.installed && !tc.can && p.offer.Guide == "" {
				t.Fatal("no way forward is named")
			}
			for _, want := range tc.has {
				if !strings.Contains(line(p), want) {
					t.Fatalf("plan lacks %q:\n%s", want, line(p))
				}
			}
			for _, bad := range tc.hasNot {
				if strings.Contains(line(p), bad) {
					t.Fatalf("plan has %q:\n%s", bad, line(p))
				}
			}
		})
	}
	if _, err := planFor(host("linux", nil), "ruby"); !errors.Is(err, dservice.ErrToolUnknown) {
		t.Fatalf("err = %v", err)
	}
}
