package valueobject

import (
	"runtime"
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
	t.Run("native absolute path", func(t *testing.T) {
		// filepath.IsAbs is OS-defined: a drive-letter path is absolute on
		// Windows and still rejected on POSIX, where it names nothing.
		source := PluginSource{Kind: enum.PluginSourcePath, Path: `C:\plugins\demo`}
		err := source.Validate()
		if runtime.GOOS == "windows" && err != nil {
			t.Fatalf("windows drive path rejected: %v", err)
		}
		if runtime.GOOS != "windows" && err == nil {
			t.Fatal("drive-letter path accepted on a POSIX host")
		}
	})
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
		"builtin empty": {Kind: enum.PluginSourceBuiltin},
		"builtin root":  {Kind: enum.PluginSourceBuiltin, Path: "."},
		"builtin up":    {Kind: enum.PluginSourceBuiltin, Path: "../x"},
		"builtin abs":   {Kind: enum.PluginSourceBuiltin, Path: "/home-assistant"},
		"builtin dirty": {Kind: enum.PluginSourceBuiltin, Path: "a//b"},
		"builtin climb": {Kind: enum.PluginSourceBuiltin, Path: "a/../b"},
		"builtin extra": {Kind: enum.PluginSourceBuiltin, Path: "home-assistant", URL: "https://example.test"},
		"builtin ref":   {Kind: enum.PluginSourceBuiltin, Path: "home-assistant", Ref: "main"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := source.Validate(); err == nil {
				t.Fatal("accepted invalid source")
			}
		})
	}
	for name, source := range map[string]PluginSource{
		"builtin":        {Kind: enum.PluginSourceBuiltin, Path: "home-assistant"},
		"builtin nested": {Kind: enum.PluginSourceBuiltin, Path: "catalog/home-assistant"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := source.Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPluginSourcePinnedAndSameOrigin(t *testing.T) {
	sha := "0123456789abcdef0123456789abcdef01234567"
	for name, source := range map[string]PluginSource{
		"builtin":       {Kind: enum.PluginSourceBuiltin, Path: "home-assistant"},
		"npm":           {Kind: enum.PluginSourceNPM, Package: "rea", Version: "1.0.0"},
		"git full sha":  {Kind: enum.PluginSourceGit, URL: "https://example.test/r", SHA: sha},
		"path":          {Kind: enum.PluginSourcePath, Path: "/tmp/plugin"},
		"git short sha": {Kind: enum.PluginSourceGit, URL: "https://example.test/r", SHA: "1234567"},
		"git ref only":  {Kind: enum.PluginSourceGit, URL: "https://example.test/r", Ref: "main"},
		"git no pin":    {Kind: enum.PluginSourceGit, URL: "https://example.test/r"},
		"git bad sha40": {Kind: enum.PluginSourceGit, URL: "https://example.test/r", SHA: "0123456789abcdef0123456789abcdef0123456z"},
	} {
		want := name == "builtin" || name == "npm" || name == "git full sha"
		if got := source.Pinned(); got != want {
			t.Fatalf("%s Pinned = %v, want %v", name, got, want)
		}
	}

	gitA := PluginSource{Kind: enum.PluginSourceGit, URL: "https://example.test/r", SHA: sha, Subdir: "plug"}
	gitB := PluginSource{Kind: enum.PluginSourceGit, URL: "https://example.test/r", Ref: "main", Subdir: "plug"}
	if !gitA.SameOrigin(gitB) || !gitB.SameOrigin(gitA) {
		t.Fatal("git sources with different pins are not same origin")
	}
	gitC := PluginSource{Kind: enum.PluginSourceGit, URL: "https://example.test/other", SHA: sha, Subdir: "plug"}
	gitD := PluginSource{Kind: enum.PluginSourceGit, URL: "https://example.test/r", SHA: sha, Subdir: "other"}
	if gitA.SameOrigin(gitC) || gitA.SameOrigin(gitD) {
		t.Fatal("different git URL or subdir counted as same origin")
	}
	npmA := PluginSource{Kind: enum.PluginSourceNPM, Package: "rea", Version: "1.0.0"}
	npmB := PluginSource{Kind: enum.PluginSourceNPM, Package: "rea", Version: "2.0.0"}
	npmC := PluginSource{Kind: enum.PluginSourceNPM, Package: "other", Version: "1.0.0"}
	if !npmA.SameOrigin(npmB) || npmA.SameOrigin(npmC) {
		t.Fatal("npm same-origin wrong")
	}
	builtinA := PluginSource{Kind: enum.PluginSourceBuiltin, Path: "home-assistant"}
	builtinB := PluginSource{Kind: enum.PluginSourceBuiltin, Path: "kiwi-flights"}
	if !builtinA.SameOrigin(PluginSource{Kind: enum.PluginSourceBuiltin, Path: "home-assistant"}) || builtinA.SameOrigin(builtinB) {
		t.Fatal("builtin same-origin wrong")
	}
	pathA := PluginSource{Kind: enum.PluginSourcePath, Path: "/tmp/a"}
	pathB := PluginSource{Kind: enum.PluginSourcePath, Path: "/tmp/b"}
	if pathA.SameOrigin(pathB) || pathA.SameOrigin(builtinA) {
		t.Fatal("path/builtin same-origin wrong")
	}
}

func TestReservedMarketplaceNames(t *testing.T) {
	for _, name := range []string{"direct", RecommendedMarketplace} {
		if !IsReservedMarketplaceName(name) {
			t.Fatalf("%q not reserved", name)
		}
	}
	for _, name := range []string{"official", "qa-market", "directx", "nusashell-recommended-x"} {
		if IsReservedMarketplaceName(name) {
			t.Fatalf("%q wrongly reserved", name)
		}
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
