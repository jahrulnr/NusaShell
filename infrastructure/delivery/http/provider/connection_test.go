package provider

import (
	"context"
	"encoding/json"
	"os/exec"
	"testing"

	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/service/codexcli"
	"github.com/jahrulnr/nusashell/infrastructure/service/openrouter"
)

// newSeamedFixture wires a real app over an in-memory vault with the same
// sign-in seams LoadBoot composes — the ChatGPT device authorizer and the
// OpenRouter key authorizer — so the connection classification runs the
// production rule, not a stub.
func newSeamedFixture(t *testing.T) *credentialFixture {
	t.Helper()
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	repo := repoprovider.NewProviderRepository(t.TempDir(), secrets)
	dir := t.TempDir()
	app := appprovider.New(repo, secrets, nil, nil,
		func(p *aggregate.Provider) (appprovider.DeviceAuthorizer, bool) {
			if !enum.ChatGPT.MatchesEndpoint(p.Endpoint()) {
				return nil, false
			}
			return codexcli.NewDeviceAuthorizer(dir, exec.LookPath), true
		},
		func(p *aggregate.Provider) (appprovider.KeyAuthorizer, bool) {
			if !enum.OpenRouter.MatchesEndpoint(p.Endpoint()) {
				return nil, false
			}
			return openrouter.NewKeyAuthorizer("https://openrouter.ai", nil), true
		},
		nil)
	return &credentialFixture{
		r:       router(Deps{Reads: app, Writes: app}),
		app:     app,
		repo:    repo,
		secrets: secrets,
	}
}

func (f *credentialFixture) seedEndpoint(t *testing.T, id, endpoint string) {
	t.Helper()
	in := appprovider.ProviderInput{
		ID: id, Name: id, Style: enum.StyleCompletion, Endpoint: endpoint,
	}
	if _, err := f.app.Upsert(context.Background(), in); err != nil {
		t.Fatalf("seed upsert: %v", err)
	}
}

// T-P2 — the GET projection carries the server's connection
// classification: api_key for a plain endpoint, oauth for the ChatGPT
// backend the device seam answers for.
func TestProviderConnectionProjection(t *testing.T) {
	f := newSeamedFixture(t)
	f.seedEndpoint(t, "plain", "https://x")
	f.seedEndpoint(t, "cg", "https://chatgpt.com/backend-api/codex")

	for id, want := range map[string]string{"plain": "api_key", "cg": "oauth"} {
		rec := do(f.r, "GET", "/api/providers/"+id)
		if rec.Code != 200 {
			t.Fatalf("%s: want 200, got %d: %s", id, rec.Code, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["connection"] != want {
			t.Fatalf("%s connection = %v, want %q", id, body["connection"], want)
		}
	}
}

// T-P4 — serviceLabel and service are the server's endpoint
// classification on the wire: always present, "" / other for an ordinary
// provider, the known service for the two OpenAI surfaces — the closed
// enum a stored preference keys on.
func TestProviderServiceLabelProjection(t *testing.T) {
	f := newSeamedFixture(t)
	f.seedEndpoint(t, "plain", "https://x")
	f.seedEndpoint(t, "cg", "https://chatgpt.com/backend-api/codex")
	f.seedEndpoint(t, "oai", "https://api.openai.com/v1")

	for id, want := range map[string][2]string{
		"plain": {"", "other"},
		"cg":    {"ChatGPT plan", "chatgpt_plan"},
		"oai":   {"OpenAI API", "openai_api"},
	} {
		rec := do(f.r, "GET", "/api/providers/"+id)
		if rec.Code != 200 {
			t.Fatalf("%s: want 200, got %d: %s", id, rec.Code, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		label, present := body["serviceLabel"]
		if !present {
			t.Fatalf("%s: serviceLabel absent from the provider document", id)
		}
		if label != want[0] {
			t.Fatalf("%s serviceLabel = %v, want %q", id, label, want[0])
		}
		service, present := body["service"]
		if !present {
			t.Fatalf("%s: service absent from the provider document", id)
		}
		if service != want[1] {
			t.Fatalf("%s service = %v, want %q", id, service, want[1])
		}
	}
}

// T-P3 — the write result embeds the same projection, so a PUT answer
// carries connection too.
func TestProviderWriteCarriesConnection(t *testing.T) {
	f := newSeamedFixture(t)
	rec := doJSON(f.r, "PUT", "/api/providers/cg",
		`{"name":"CG","style":"responses","endpoint":"https://chatgpt.com/backend-api/codex","models":[]}`)
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["connection"] != "oauth" {
		t.Fatalf("write result connection = %v, want oauth", body["connection"])
	}
}
