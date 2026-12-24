package aggregate

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func localProvider(t *testing.T, endpoint string) Provider {
	t.Helper()
	p, err := NewProvider("p", "p", endpoint, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestOnThisMachine(t *testing.T) {
	cases := []struct {
		endpoint string
		want     bool
	}{
		{"http://localhost:11434", true},
		{"http://LOCALHOST:11434", true},
		{"http://localhost.:11434", false},
		{"http://foo.localhost:11434", false},
		{"http://127.0.0.1:11434", true},
		{"http://127.1.2.3:8080", true},
		{"http://[::1]:11434", true},
		{"http://[::ffff:127.0.0.1]:11434", true},
		{"https://ollama.com", false},
		{"http://192.168.1.10:11434", false},
		{"http://10.0.0.5:11434", false},
		{"http://0.0.0.0:11434", false},
		{"http://host.docker.internal:11434", false},
		{"http://127.0.0.1.evil.com", false},
		{"http://localhost.evil.com", false},
	}
	for _, c := range cases {
		if got := localProvider(t, c.endpoint).OnThisMachine(); got != c.want {
			t.Errorf("OnThisMachine(%q) = %v, want %v", c.endpoint, got, c.want)
		}
	}
}

func TestOnThisMachineAggregatorNeverLocal(t *testing.T) {
	p := localProvider(t, "http://localhost:4000")
	if err := p.SetAggregator(enum.AggregatorNineRouter); err != nil {
		t.Fatal(err)
	}
	if p.OnThisMachine() {
		t.Error("an aggregator on loopback is not local — it forwards unnamed")
	}
}
