package system

import "testing"

func TestMergeWindowsPathListsKeepsSpacedEntriesAndPrecedence(t *testing.T) {
	machine := `C:\Windows\System32;C:\Program Files\nodejs`
	user := `C:\Users\Test User\AppData\Local\Microsoft\WindowsApps;C:\Users\Test User\AppData\Local\devin\cli\bin;C:\Users\Test User\AppData\Local\NusaShell\bin`
	process := `C:\Windows\System32;C:\Users\Test User\AppData\Local\NusaShell\bin;C:\Tools\with space\bin`
	got := mergeWindowsPathLists(machine, user, process)
	want := machine + `;` + user + `;C:\Tools\with space\bin`
	if got != want {
		t.Fatalf("mergeWindowsPathLists() = %q, want %q", got, want)
	}
}

func TestMergeWindowsPathListsDeduplicatesCaseAndTrailingSlash(t *testing.T) {
	got := mergeWindowsPathLists(
		`C:\Users\Test User\AppData\Local\devin\cli\bin`,
		`c:\users\test user\appdata\local\devin\cli\bin\`,
	)
	want := `C:\Users\Test User\AppData\Local\devin\cli\bin`
	if got != want {
		t.Fatalf("mergeWindowsPathLists() = %q, want %q", got, want)
	}
}

func TestWindowsPathExtensions(t *testing.T) {
	got := windowsPathExtensions(".COM;.EXE;bat;.CMD")
	want := []string{".com", ".exe", ".bat", ".cmd"}
	if len(got) != len(want) {
		t.Fatalf("windowsPathExtensions() = %#v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("windowsPathExtensions()[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestWindowsExecutableCandidates(t *testing.T) {
	got := windowsExecutableCandidates("devin", ".EXE;.CMD")
	want := []string{"devin.exe", "devin.cmd"}
	if len(got) != len(want) {
		t.Fatalf("windowsExecutableCandidates() = %#v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("windowsExecutableCandidates()[%d] = %q, want %q", i, got[i], want[i])
		}
	}
	got = windowsExecutableCandidates(`C:\Users\Test User\AppData\Local\devin\cli\bin\devin.exe`, ".EXE;.CMD")
	if len(got) == 0 || got[0] != `C:\Users\Test User\AppData\Local\devin\cli\bin\devin.exe` {
		t.Fatalf("explicit suffix candidates = %#v", got)
	}
}

func TestWindowsEnvironmentExpansionUsesRegistryValues(t *testing.T) {
	process := []string{
		`PATH=C:\process\only`,
		`MACHINECASE=process-value`,
	}
	machine := map[string]windowsEnvValue{
		`NVM_SYMLINK`: {value: `C:\machine\nodejs`},
		`MachineCase`: {value: `machine-value`},
		`Path`:        {value: `%NVM_SYMLINK%;C:\machine\bin`, expand: true},
	}
	user := map[string]windowsEnvValue{
		`nvm_symlink`: {value: `C:\nvm4w\nodejs`},
		`PATH`:        {value: `%NVM_SYMLINK%;C:\Users\Test User\AppData\Roaming\npm;%UNKNOWN_VAR%\bin`, expand: true},
	}
	vars := windowsEnvironmentMap(process, machine, user)
	if got := vars[`NVM_SYMLINK`]; got != `C:\nvm4w\nodejs` {
		t.Fatalf("HKCU NVM_SYMLINK = %q, want it to override HKLM", got)
	}
	if got := vars[`MACHINECASE`]; got != `machine-value` {
		t.Fatalf("machine override = %q, want case-insensitive HKLM over process", got)
	}
	got := expandWindowsEnvVars(windowsRawEnvValue(user, "path"), vars)
	want := `C:\nvm4w\nodejs;C:\Users\Test User\AppData\Roaming\npm;%UNKNOWN_VAR%\bin`
	if got != want {
		t.Fatalf("expanded user PATH = %q, want %q", got, want)
	}
	got = expandWindowsEnvVars(windowsRawEnvValue(machine, "path"), vars)
	want = `C:\nvm4w\nodejs;C:\machine\bin`
	if got != want {
		t.Fatalf("expanded machine PATH = %q, want %q", got, want)
	}
}

func TestExpandWindowsEnvVarsLeavesUnknownAndUnterminatedLiteral(t *testing.T) {
	got := expandWindowsEnvVars(`%KNOWN%;%UNKNOWN%;100%;%UNCLOSED`, map[string]string{`KNOWN`: `C:\value`})
	want := `C:\value;%UNKNOWN%;100%;%UNCLOSED`
	if got != want {
		t.Fatalf("expandWindowsEnvVars() = %q, want %q", got, want)
	}
}

func TestWindowsPathEntryEdits(t *testing.T) {
	const dir = `C:\Users\Ana Putri\AppData\Local\NusaShell\bin`
	vars := map[string]string{"LOCALAPPDATA": `C:\Users\Ana Putri\AppData\Local`}
	for _, tc := range []struct{ name, list, added, removed string }{
		{"no PATH yet", "", dir, ""},
		{"own entries keep their text", `%USERPROFILE%\go\bin;;C:\Tools\`, `%USERPROFILE%\go\bin;;C:\Tools\;` + dir, `%USERPROFILE%\go\bin;;C:\Tools\`},
		{"trailing separator", `C:\Tools;`, `C:\Tools;` + dir, `C:\Tools;`},
		{"there in another spelling", `c:\users\ana putri\appdata\local\nusashell\BIN\;C:\Tools`, `c:\users\ana putri\appdata\local\nusashell\BIN\;C:\Tools`, `C:\Tools`},
		{"there through a variable", `C:\Tools;%LocalAppData%\NusaShell\bin`, `C:\Tools;%LocalAppData%\NusaShell\bin`, `C:\Tools`},
		{"a longer directory is another one", dir + `2`, dir + `2;` + dir, dir + `2`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.list
			if !windowsPathHas(got, dir, vars) {
				got = windowsPathWith(got, dir)
			}
			if got != tc.added {
				t.Errorf("added: %q, want %q", got, tc.added)
			}
			if !windowsPathHas(got, dir, vars) {
				t.Errorf("%q is not seen as holding the directory", got)
			}
			if got := windowsPathWithout(tc.list, dir, vars); got != tc.removed {
				t.Errorf("removed: %q, want %q", got, tc.removed)
			}
		})
	}
}
