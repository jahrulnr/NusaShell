package valueobject

import (
	"strings"
	"testing"
)

func testApp() *PluginApp {
	return &PluginApp{
		Program: &PluginProgram{
			Name: "mailprog", Version: "1.0.0", Base: "https://example.test/v1/",
			Builds: map[string]PluginProgramBuild{
				"linux/amd64": {File: "mail.tgz", SHA256: strings.Repeat("a", 64), Size: 100, Command: "bin/mail"},
			},
		},
		Files:        map[string]string{"mail.toml": "mail.toml.tmpl"},
		ArgsWhen:     []PluginArgsWhen{{Server: "mail", Setting: "allow_write", Args: []string{"--allow-write"}}},
		RequiredWhen: []PluginRequiredWhen{{Setting: "allow_write", Requires: "imap_server"}},
		Check: &PluginCheck{
			Server: "mail", Settings: []string{"address"}, Args: []string{"check"},
			Failures: []PluginCheckFail{{Match: "LOGIN", Text: "bad login"}},
		},
		Presets: &PluginPresets{Setting: "address", Options: []PluginPresetOption{
			{Title: "Gmail", Domains: []string{"gmail.com"}, Values: map[string]string{"imap_server": "imap.gmail.com"}, Help: "https://example.test/help"},
		}},
	}
}

func testConfig() []PluginUserConfig {
	return []PluginUserConfig{
		{Key: "address", Type: "string", Required: true},
		{Key: "password", Type: "string", Sensitive: true},
		{Key: "imap_server", Type: "string"},
		{Key: "allow_write", Type: "boolean", Default: "false"},
	}
}

func testServers() map[string]PluginMCPServer {
	return map[string]PluginMCPServer{"mail": {Command: "prog"}}
}

func TestPluginAppValidate(t *testing.T) {
	if err := testApp().Validate(testConfig(), testServers()); err != nil {
		t.Fatalf("valid block rejected: %v", err)
	}
	cases := map[string]func(*PluginApp){
		"http base": func(a *PluginApp) { a.Program.Base = "http://example.test/" },
		"bad sha": func(a *PluginApp) {
			a.Program.Builds["linux/amd64"] = PluginProgramBuild{File: "x.tgz", SHA256: "xyz", Size: 1, Command: "x"}
		},
		"escaping file": func(a *PluginApp) {
			a.Program.Builds["linux/amd64"] = PluginProgramBuild{File: "../x.tgz", SHA256: strings.Repeat("a", 64), Size: 1, Command: "x"}
		},
		"escaping cmd": func(a *PluginApp) {
			a.Program.Builds["linux/amd64"] = PluginProgramBuild{File: "x.tgz", SHA256: strings.Repeat("a", 64), Size: 1, Command: "../x"}
		},
		"zero size": func(a *PluginApp) {
			a.Program.Builds["linux/amd64"] = PluginProgramBuild{File: "x.tgz", SHA256: strings.Repeat("a", 64), Size: 0, Command: "x"}
		},
		"bad platform": func(a *PluginApp) {
			a.Program.Builds["linux"] = PluginProgramBuild{File: "x.tgz", SHA256: strings.Repeat("a", 64), Size: 1, Command: "x"}
		},
		"unknown server":  func(a *PluginApp) { a.ArgsWhen[0].Server = "nope" },
		"nonbool trigger": func(a *PluginApp) { a.ArgsWhen[0].Setting = "address" },
		"undeclared need": func(a *PluginApp) { a.RequiredWhen[0].Requires = "ghost" },
		"template escape": func(a *PluginApp) { a.Files["x"] = "../escape.tmpl" },
		"file escape":     func(a *PluginApp) { a.Files["../x"] = "x.tmpl" },
		"http help":       func(a *PluginApp) { a.Presets.Options[0].Help = "http://example.test" },
		"check no server": func(a *PluginApp) { a.Check.Server = "nope" },
	}
	for name, mutate := range cases {
		app := testApp()
		mutate(app)
		if err := app.Validate(testConfig(), testServers()); err == nil {
			t.Fatalf("%s: invalid block accepted", name)
		}
	}
}

func TestPluginAppArgsMissingCheck(t *testing.T) {
	app := testApp()
	values := PluginConfigValues{"allow_write": "true", "imap_server": "imap.x"}
	if got := app.Args("mail", values); len(got) != 1 || got[0] != "--allow-write" {
		t.Fatalf("args = %v", got)
	}
	if got := app.Args("mail", PluginConfigValues{"allow_write": "false"}); len(got) != 0 {
		t.Fatalf("args with switch off = %v", got)
	}
	if got := app.Args("other", values); len(got) != 0 {
		t.Fatalf("args for other server = %v", got)
	}
	if got := app.Missing(PluginConfigValues{"allow_write": "true"}); len(got) != 1 || got[0] != "imap_server" {
		t.Fatalf("missing = %v", got)
	}
	if got := app.Missing(PluginConfigValues{"allow_write": "true", "imap_server": "x"}); len(got) != 0 {
		t.Fatalf("missing with value = %v", got)
	}
	if got := app.CheckFailure("dial tcp: LOGIN failed"); got != "bad login" {
		t.Fatalf("check failure = %q", got)
	}
	if got := app.CheckFailure("all good"); got != "" {
		t.Fatalf("check failure on clean output = %q", got)
	}
}

// TestLaunchKeepsSecretBytes proves a stored value containing ${...} reaches
// the process byte-for-byte: host variables must not expand inside user
// values, while ${X:-default} spellings keep working.
func TestLaunchKeepsSecretBytes(t *testing.T) {
	secret := "a${HOME}b${X:-z}$1`\\"
	server := PluginMCPServer{
		Command: "prog",
		Args:    []string{"--pw", "${user_config.password}", "--def", "${UNSET_VAR_X9:-fallback}", "--root", "${X:-${CLAUDE_PLUGIN_ROOT}/y}", "--cfg", "${X:-${user_config.password}}"},
		Env:     map[string]string{"PW": "${user_config.password}"},
		Headers: map[string]string{"X-Token": "${user_config.password}"},
	}
	vars := PluginVars{Root: "/plugin/root", Config: PluginConfigValues{"password": secret}}
	out := server.Launch(vars, []string{"HOME=/host/home", "X=/host/x"})
	want := []string{"--pw", secret, "--def", "fallback", "--root", "/host/x", "--cfg", "/host/x"}
	if strings.Join(out.Args, "|") != strings.Join(want, "|") {
		t.Fatalf("args = %q", out.Args)
	}
	if out.Env["PW"] != secret {
		t.Fatalf("env PW = %q", out.Env["PW"])
	}
	if out.Headers["X-Token"] != secret {
		t.Fatalf("header = %q", out.Headers["X-Token"])
	}
	// Without X set the defaults resolve — including the user_config one.
	out2 := server.Launch(vars, nil)
	if out2.Args[7] != secret {
		t.Fatalf("default user_config arg = %q", out2.Args[7])
	}
	if out2.Args[5] != "/plugin/root/y" {
		t.Fatalf("default root arg = %q", out2.Args[5])
	}
}
