package valueobject

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestPluginIDValidationAndRoundTrip(t *testing.T) {
	id, err := ParsePluginID("demo-plugin@direct")
	if err != nil {
		t.Fatal(err)
	}
	if id.String() != "demo-plugin@direct" || id.Name() != "demo-plugin" || id.Marketplace() != "direct" {
		t.Fatalf("id = %+v", id)
	}
	for _, bad := range []string{"Demo@direct", "demo@Direct", "demo", "demo@", "demo@direct@x", "-demo@direct"} {
		if _, err := ParsePluginID(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestPluginSourceValidate(t *testing.T) {
	for name, source := range map[string]PluginSource{
		"path": {Kind: enum.PluginSourcePath, Path: "/tmp/plugin"},
		"git":  {Kind: enum.PluginSourceGit, URL: "https://example.test/repo.git", SHA: "1234567", Subdir: "plugins/demo"},
		"ssh":  {Kind: enum.PluginSourceGit, URL: "git@example.test:repo.git"},
		"file": {Kind: enum.PluginSourceGit, URL: "file:///tmp/repo.git"},
		"npm":  {Kind: enum.PluginSourceNPM, Package: "@morluto/rea", Version: "7.1.0-beta.1+build.5"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := source.Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
	for name, source := range map[string]PluginSource{
		"relative path": {Kind: enum.PluginSourcePath, Path: "plugin"},
		"empty git":     {Kind: enum.PluginSourceGit},
		"bad scheme":    {Kind: enum.PluginSourceGit, URL: "http://example.test/repo.git"},
		"short sha":     {Kind: enum.PluginSourceGit, URL: "https://example.test/r", SHA: "abc"},
		"bad sha":       {Kind: enum.PluginSourceGit, URL: "https://example.test/r", SHA: "123456z"},
		"parent subdir": {Kind: enum.PluginSourceGit, URL: "https://example.test/r", Subdir: "../x"},
		"nested parent": {Kind: enum.PluginSourceGit, URL: "https://example.test/r", Subdir: "a/../b"},
		"npm range":     {Kind: enum.PluginSourceNPM, Package: "rea", Version: "^7.1.0"},
		"npm tag":       {Kind: enum.PluginSourceNPM, Package: "rea", Version: "latest"},
		"npm flag":      {Kind: enum.PluginSourceNPM, Package: "--registry=x", Version: "1.0.0"},
		"npm upper":     {Kind: enum.PluginSourceNPM, Package: "Rea", Version: "1.0.0"},
		"npm bare":      {Kind: enum.PluginSourceNPM, Package: "rea"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := source.Validate(); err == nil {
				t.Fatal("accepted invalid source")
			}
		})
	}
}

func TestPluginVarsAndLaunchExpansion(t *testing.T) {
	vars := PluginVars{Root: "/plugins/demo", Data: "/data/demo", Config: PluginConfigValues{"token": "secret-token", "region": "eu"}, Secret: map[string]bool{"token": true}}
	text := "${CLAUDE_PLUGIN_ROOT}/a ${PLUGIN_ROOT}/b ${CURSOR_PLUGIN_ROOT}/c ${CLAUDE_PLUGIN_DATA}/d ${PLUGIN_DATA}/e ${OTHER}"
	got := vars.Expand(text)
	want := "/plugins/demo/a /plugins/demo/b /plugins/demo/c /data/demo/d /data/demo/e ${OTHER}"
	if got != want {
		t.Fatalf("Expand = %q, want %q", got, want)
	}
	env := vars.Env()
	for _, name := range []string{"CLAUDE_PLUGIN_ROOT", "PLUGIN_ROOT", "CURSOR_PLUGIN_ROOT"} {
		if env[name] != vars.Root {
			t.Fatalf("%s = %q", name, env[name])
		}
	}
	for _, name := range []string{"CLAUDE_PLUGIN_DATA", "PLUGIN_DATA"} {
		if env[name] != vars.Data {
			t.Fatalf("%s = %q", name, env[name])
		}
	}

	server := PluginMCPServer{
		Command: "${CLAUDE_PLUGIN_ROOT}/bin/run",
		Args:    []string{"--home=${HOME}", "--missing=${MISSING}", "--default=${MISSING:-fallback}", "${user_config.token}"},
		Env: map[string]string{
			"PLUGIN_ROOT": "server-wins",
			"PATH_INFO":   "${PLUGIN_ROOT}/share",
			"TOKEN":       "${user_config.token}",
		},
	}
	launched := server.Launch(vars, []string{"HOME=/home/owner"})
	if launched.Command != "/plugins/demo/bin/run" {
		t.Fatalf("command = %q", launched.Command)
	}
	wantArgs := []string{"--home=/home/owner", "--missing=", "--default=fallback", "secret-token"}
	for i := range wantArgs {
		if launched.Args[i] != wantArgs[i] {
			t.Fatalf("arg %d = %q, want %q", i, launched.Args[i], wantArgs[i])
		}
	}
	if launched.Env["PLUGIN_ROOT"] != "server-wins" || launched.Env["CLAUDE_PLUGIN_ROOT"] != vars.Root || launched.Env["PLUGIN_DATA"] != vars.Data {
		t.Fatalf("stdio env merge = %+v", launched.Env)
	}
	if launched.Env["PATH_INFO"] != "/plugins/demo/share" || launched.Env["TOKEN"] != "secret-token" {
		t.Fatalf("expanded env = %+v", launched.Env)
	}
	if launched.Env["CLAUDE_PLUGIN_OPTION_TOKEN"] != "secret-token" || launched.Env["CLAUDE_PLUGIN_OPTION_REGION"] != "eu" {
		t.Fatalf("option env = %+v", launched.Env)
	}
	textVars := vars.ForText()
	if got := textVars.Expand("${user_config.token}/${user_config.region}"); got != "/eu" {
		t.Fatalf("ForText expansion = %q", got)
	}

	remote := PluginMCPServer{Type: "http", URL: "${PLUGIN_ROOT}/${MISSING:-api}", Headers: map[string]string{"X": "${HOME}"}}
	launchedRemote := remote.Launch(vars, []string{"HOME=/home/owner"})
	if launchedRemote.URL != "/plugins/demo/api" || launchedRemote.Headers["X"] != "/home/owner" {
		t.Fatalf("remote launch = %+v", launchedRemote)
	}
	if len(launchedRemote.Env) != 0 {
		t.Fatalf("remote env = %+v", launchedRemote.Env)
	}
}

func TestPluginConfigValidationAndMissing(t *testing.T) {
	manifest := PluginManifest{Components: PluginComponents{UserConfig: []PluginUserConfig{
		{Key: "token", Type: "string", Required: true, Sensitive: true},
		{Key: "region", Type: "string", Default: "us"},
		{Key: "count", Type: "number"},
		{Key: "enabled", Type: "boolean"},
		{Key: "anything", Type: "mystery"},
	}}}
	for name, values := range map[string]PluginConfigValues{
		"valid":         {"token": "x", "count": "1.5", "enabled": "false", "anything": "free form"},
		"unknown type":  {"anything": "not scalar checked"},
		"missing token": {"region": "eu"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := manifest.CheckConfig(values); err != nil {
				t.Fatal(err)
			}
		})
	}
	for name, values := range map[string]PluginConfigValues{
		"unknown":       {"surprise": "x"},
		"bad number":    {"count": "abc"},
		"bad boolean":   {"enabled": "yes"},
		"upper boolean": {"enabled": "TRUE"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := manifest.CheckConfig(values); err == nil {
				t.Fatal("invalid config accepted")
			}
		})
	}
	if got := manifest.MissingConfig(PluginConfigValues{}); len(got) != 1 || got[0] != "token" {
		t.Fatalf("missing = %+v", got)
	}
	if got := manifest.MissingConfig(PluginConfigValues{"token": "x"}); len(got) != 0 {
		t.Fatalf("missing after token = %+v", got)
	}
	manifest.Components.UserConfig[0].Default = "built-in"
	if got := manifest.MissingConfig(PluginConfigValues{}); len(got) != 0 {
		t.Fatalf("missing with default = %+v", got)
	}
}
