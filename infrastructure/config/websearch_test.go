package config

import (
	"errors"
	"strings"
	"testing"
)

func TestWebSearchDefaults(t *testing.T) {
	c := NewConfig().WebSearch
	if !c.On() || c.Backend != "auto" || c.Brave.Enabled != "on" || c.Serper.Enabled != "off" || c.Tavily.Enabled != "auto" ||
		c.Pixabay.Enabled != "off" || c.Pexels.Enabled != "off" || c.YouTube.Enabled != "off" || c.Google.Enabled != "off" ||
		c.GitHub.Enabled != "on" || c.GitHub.SearchIssues != "on" || c.Limit != 0 || c.Timeout != 0 {
		t.Fatalf("defaults: %+v", c)
	}
	if err := c.validate(); err != nil {
		t.Fatal(err)
	}
}

func TestWebSearchValidate(t *testing.T) {
	cases := map[string]string{
		`{"websearch":{"limit":51}}`:              "websearch.limit",
		`{"websearch":{"timeout":"500ms"}}`:       "websearch.timeout",
		`{"websearch":{"max_response_bytes":10}}`: "max_response_bytes",
		`{"websearch":{"max_raw_bytes":1024}}`:    "max_raw_bytes",
		`{"websearch":{"backend":"google"}}`:      "websearch.backend",
		`{"websearch":{"backend":"provider"}}`:    "websearch.provider",
		`{"websearch":{"backend":"acp"}}`:         "websearch.agent",
		`{"websearch":{"backend":"acp","agent":"claude","agent_options":[{"id":" ","value":"x"}]}}`:                                   "invalid option",
		`{"websearch":{"backend":"acp","agent":"claude","agent_options":[{"id":"mode","value":""}]}}`:                                 "invalid option",
		`{"websearch":{"backend":"acp","agent":"claude","agent_options":[{"id":"mode","value":"ask"},{"id":"mode","value":"plan"}]}}`: "picked twice",
		`{"websearch":{"brave":{"key_ref":"BSA123literal"}}}`:                                                                         "vault",
		`{"websearch":{"github":{"enabled":"yes"}}}`:                                                                                  "on or off",
		`{"websearch":{"pixabay":{"enabled":"yes"}}}`:                                                                                 "websearch.pixabay.enabled",
		`{"websearch":{"pixabay":{"key_ref":"px-key"}}}`:                                                                              "websearch.pixabay.key_ref",
		`{"websearch":{"pexels":{"enabled":"maybe"}}}`:                                                                                "websearch.pexels.enabled",
		`{"websearch":{"pexels":{"key_ref":"px-key"}}}`:                                                                               "websearch.pexels.key_ref",
		`{"websearch":{"youtube":{"enabled":"on "}}}`:                                                                                 "websearch.youtube.enabled",
		`{"websearch":{"youtube":{"key_ref":"AIza-literal"}}}`:                                                                        "websearch.youtube.key_ref",
		`{"websearch":{"tavily":{"enabled":"yes"}}}`:                                                                                  "websearch.tavily.enabled must be auto, on, or off",
		`{"websearch":{"google":{"enabled":"on "}}}`:                                                                                  "websearch.google.enabled",
		`{"websearch":{"google":{"key_ref":"AIza-literal"}}}`:                                                                         "websearch.google.key_ref",
		`{"websearch":{"user_agent":"a\nb"}}`:                                                                                         "one line",
	}
	for doc, want := range cases {
		if _, err := Validate([]byte(doc)); err == nil || !strings.Contains(errors.Unwrap(err).Error(), want) {
			t.Errorf("%s: %v, want %q", doc, err, want)
		}
	}
	ok := `{"websearch":{"limit":20,"timeout":"15s","backend":"provider","provider":"omniroute","brave":{"enabled":"off","key_ref":"secret:websearch/brave/api_key"},"github":{"token_ref":"env:GITHUB_TOKEN","search_issues":"off"},"pixabay":{"enabled":"on","key_ref":"env:PIXABAY_API_KEY"},"pexels":{"enabled":"on","key_ref":"secret:websearch/pexels/api_key"},"youtube":{"enabled":"off","key_ref":"env:YOUTUBE_API_KEY"},"google":{"enabled":"on","key_ref":"env:GOOGLE_API_KEY"},"tavily":{"enabled":"auto"}}}`
	c, err := Validate([]byte(ok))
	if err != nil {
		t.Fatal(err)
	}
	if c.WebSearch.Brave.Enabled != "off" || c.WebSearch.GitHub.SearchIssues != "off" || c.WebSearch.Serper.Enabled != "off" {
		t.Fatalf("%+v", c.WebSearch)
	}
	if c.WebSearch.Pixabay.Enabled != "on" || c.WebSearch.Pexels.KeyRef != "secret:websearch/pexels/api_key" ||
		c.WebSearch.YouTube.Enabled != "off" || c.WebSearch.YouTube.KeyRef != "env:YOUTUBE_API_KEY" ||
		c.WebSearch.Google.Enabled != "on" || c.WebSearch.Google.KeyRef != "env:GOOGLE_API_KEY" ||
		c.WebSearch.Tavily.Enabled != "auto" {
		t.Fatalf("media sources = %+v", c.WebSearch)
	}

	acp := `{"websearch":{"backend":"acp","agent":" claude ","agent_options":[{"id":"model","value":"fake-smart"},{"id":"mode","value":"read-only"}]}}`
	c, err = Validate([]byte(acp))
	if err != nil {
		t.Fatal(err)
	}
	if c.WebSearch.Agent != "claude" || len(c.WebSearch.AgentOptions) != 2 || c.WebSearch.AgentOptions[0].ID != "model" {
		t.Fatalf("acp config = %+v", c.WebSearch)
	}
}
