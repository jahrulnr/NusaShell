package valueobject

import "testing"

func TestValidatePluginAccountID(t *testing.T) {
	for _, ok := range []string{"work", "a", "personal_2", "abcdefghijklmnop"} {
		if err := ValidatePluginAccountID(ok); err != nil {
			t.Fatalf("%q rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "1abc", "Abc", "a-b", "a.b", "a b", "../x", "a/b", "aaaaaaaaaaaaaaaaa"} {
		if err := ValidatePluginAccountID(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestPluginAppValidateAccountScoped(t *testing.T) {
	app := testApp()
	app.AccountScoped = true
	if err := app.Validate(testConfig(), testServers()); err != nil {
		t.Fatalf("valid scoped block rejected: %v", err)
	}

	fresh := func() (*PluginApp, []PluginUserConfig, map[string]PluginMCPServer) {
		app := testApp()
		app.AccountScoped = true
		cfg := append([]PluginUserConfig(nil), testConfig()...)
		srv := map[string]PluginMCPServer{}
		for k, v := range testServers() {
			srv[k] = v
		}
		return app, cfg, srv
	}

	cases := map[string]func(*PluginApp, []PluginUserConfig, map[string]PluginMCPServer){
		"no program": func(a *PluginApp, c []PluginUserConfig, s map[string]PluginMCPServer) {
			a.Program = nil
		},
		"password not sensitive": func(a *PluginApp, c []PluginUserConfig, s map[string]PluginMCPServer) {
			for i := range c {
				if c[i].Key == "password" {
					c[i].Sensitive = false
				}
			}
		},
		"no check": func(a *PluginApp, c []PluginUserConfig, s map[string]PluginMCPServer) {
			a.Check = nil
		},
		"two stdio": func(a *PluginApp, c []PluginUserConfig, s map[string]PluginMCPServer) {
			s["other"] = PluginMCPServer{Command: "prog2"}
		},
		"no stdio": func(a *PluginApp, c []PluginUserConfig, s map[string]PluginMCPServer) {
			for name := range s {
				s[name] = PluginMCPServer{URL: "https://example.test/mcp"}
			}
		},
	}
	for name, mutate := range cases {
		app, cfg, srv := fresh()
		mutate(app, cfg, srv)
		if err := app.Validate(cfg, srv); err == nil {
			t.Fatalf("%s: invalid scoped block accepted", name)
		}
	}

	// A config without the password key at all is rejected too.
	app, cfg, srv := fresh()
	kept := cfg[:0]
	for _, entry := range cfg {
		if entry.Key != "password" {
			kept = append(kept, entry)
		}
	}
	if err := app.Validate(kept, srv); err == nil {
		t.Fatal("missing password key: invalid scoped block accepted")
	}
}
