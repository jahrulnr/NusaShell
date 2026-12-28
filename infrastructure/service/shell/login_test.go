package shell

import (
	"path/filepath"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestLoginCommand(t *testing.T) {
	h := &valueobject.TerminalHistory{Key: "p_A", Dir: "/hist/p_A", Integration: "/int"}
	const psScript = `if (Get-Command Set-PSReadLineOption -ErrorAction SilentlyContinue) { Set-PSReadLineOption -HistorySavePath $env:NUSASHELL_HISTFILE }; Remove-Item Env:NUSASHELL_HISTFILE -ErrorAction SilentlyContinue`
	const fishCmd = `set -q fish_history; and test -z "$fish_history"; or set -g fish_history nusashell_p_A`
	pwshArgv := func(goos, program string) []string {
		argv := []string{program}
		if goos != "windows" {
			argv = append(argv, "-Login")
		}
		return append(argv, "-NoLogo", "-NoExit", "-Command", psScript)
	}
	psArgv := func(program string) []string {
		return append([]string{program}, "-NoLogo", "-NoExit", "-Command", psScript)
	}
	cases := []struct {
		name     string
		goos     string
		program  string
		h        *valueobject.TerminalHistory
		env      map[string]string
		wantArgv []string
		wantEnv  map[string]string
	}{
		{"no history", "linux", "/bin/bash", nil, nil, []string{"/bin/bash", "-l"}, nil},
		{"no history pwsh keeps plain", "linux", "pwsh", nil, nil, []string{"pwsh", "-l"}, nil},
		{"no history powershell drops logo", "linux", "powershell", nil, nil, []string{"powershell", "-NoLogo"}, nil},
		{"bash", "linux", "/bin/bash", h, nil,
			[]string{"/bin/bash", "--init-file", filepath.Join("/int", "bashrc"), "-i"},
			map[string]string{"NUSASHELL_HISTFILE": filepath.Join("/hist/p_A", "bash_history")}},
		{"zsh without owner ZDOTDIR", "linux", "/usr/bin/zsh", h, nil,
			[]string{"/usr/bin/zsh", "-l"},
			map[string]string{"ZDOTDIR": "/int", "NUSASHELL_HISTFILE": filepath.Join("/hist/p_A", "zsh_history")}},
		{"zsh with owner ZDOTDIR", "linux", "/usr/bin/zsh", h, map[string]string{"ZDOTDIR": "/zd"},
			[]string{"/usr/bin/zsh", "-l"},
			map[string]string{"ZDOTDIR": "/int", "NUSASHELL_HISTFILE": filepath.Join("/hist/p_A", "zsh_history"), "NUSASHELL_ZDOTDIR": "/zd"}},
		{"fish", "linux", "/usr/bin/fish", h, nil,
			[]string{"/usr/bin/fish", "-l", "-C", fishCmd}, nil},
		{"pwsh", "linux", "pwsh", h, nil, pwshArgv("linux", "pwsh"),
			map[string]string{"NUSASHELL_HISTFILE": filepath.Join("/hist/p_A", "powershell_history.txt")}},
		{"powershell exe", "linux", "powershell.exe", h, nil, psArgv("powershell.exe"),
			map[string]string{"NUSASHELL_HISTFILE": filepath.Join("/hist/p_A", "powershell_history.txt")}},
		{"windows powershell path on linux", "linux", `C:\Tools\PowerShell\powershell.exe`, h, nil, psArgv(`C:\Tools\PowerShell\powershell.exe`),
			map[string]string{"NUSASHELL_HISTFILE": filepath.Join("/hist/p_A", "powershell_history.txt")}},
		{"unknown shell", "linux", "/bin/dash", h, nil, []string{"/bin/dash", "-l"}, nil},
		{"bare bash name", "linux", "bash", h, nil,
			[]string{"bash", "--init-file", filepath.Join("/int", "bashrc"), "-i"},
			map[string]string{"NUSASHELL_HISTFILE": filepath.Join("/hist/p_A", "bash_history")}},
		// Windows rows.
		{"windows cmd no history", "windows", `C:\Windows\System32\cmd.exe`, nil, nil,
			[]string{`C:\Windows\System32\cmd.exe`}, nil},
		{"windows cmd with history", "windows", `C:\Windows\System32\cmd.exe`, h, nil,
			[]string{`C:\Windows\System32\cmd.exe`}, nil},
		{"windows powershell no history", "windows", `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, nil, nil,
			[]string{`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, "-NoLogo"}, nil},
		{"windows pwsh no history", "windows", `C:\Program Files\PowerShell\7\pwsh.exe`, nil, nil,
			[]string{`C:\Program Files\PowerShell\7\pwsh.exe`, "-NoLogo"}, nil},
		{"windows pwsh history has no -Login", "windows", "pwsh", h, nil, pwshArgv("windows", "pwsh"),
			map[string]string{"NUSASHELL_HISTFILE": filepath.Join("/hist/p_A", "powershell_history.txt")}},
		{"windows git bash no history", "windows", `C:\Program Files\Git\bin\bash.exe`, nil, nil,
			[]string{`C:\Program Files\Git\bin\bash.exe`, "-l"}, map[string]string{"CHERE_INVOKING": "1"}},
		{"windows git bash history", "windows", `C:\Program Files\Git\bin\bash.exe`, h, nil,
			[]string{`C:\Program Files\Git\bin\bash.exe`, "--init-file", "/int/bashrc", "-i"},
			map[string]string{"NUSASHELL_HISTFILE": "/hist/p_A/bash_history", "CHERE_INVOKING": "1"}},
		{"windows bash backslash history paths", "windows", "bash", &valueobject.TerminalHistory{Key: "p_B", Dir: `C:\hist\p_B`, Integration: `C:\int`}, nil,
			[]string{"bash", "--init-file", "C:/int/bashrc", "-i"},
			map[string]string{"NUSASHELL_HISTFILE": "C:/hist/p_B/bash_history", "CHERE_INVOKING": "1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			argv, env := loginCommand(tc.goos, tc.program, tc.h, func(k string) string { return tc.env[k] })
			if len(argv) != len(tc.wantArgv) {
				t.Fatalf("argv = %v, want %v", argv, tc.wantArgv)
			}
			for i := range argv {
				if argv[i] != tc.wantArgv[i] {
					t.Fatalf("argv = %v, want %v", argv, tc.wantArgv)
				}
			}
			if len(env) != len(tc.wantEnv) {
				t.Fatalf("env = %v, want %v", env, tc.wantEnv)
			}
			for k, v := range tc.wantEnv {
				if env[k] != v {
					t.Fatalf("env[%q] = %q, want %q (env %v)", k, env[k], v, env)
				}
			}
		})
	}
}
