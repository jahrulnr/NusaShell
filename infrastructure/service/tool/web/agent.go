package toolweb

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

var markdownWebLink = regexp.MustCompile(`\[([^\]\n]+)\]\((https?://[^)\s]+)\)`)

type acpCitation struct {
	Title   string   `json:"title"`
	URL     string   `json:"url"`
	Sources []string `json:"sources"`
}

type acpBackendAgent struct {
	ID    string `json:"id"`
	Model string `json:"model,omitempty"`
}

type acpSearchDocument struct {
	Query        string          `json:"query"`
	ResultType   string          `json:"resultType"`
	Answer       string          `json:"answer"`
	Results      []acpCitation   `json:"results"`
	BackendAgent acpBackendAgent `json:"backendAgent"`
}

// acpCitations reads the Markdown web links an agent cited, in order. Links
// dedupe by URL; only syntactically valid http/https URLs with a host count
// as citations. A positive limit caps the requested result count.
func acpCitations(text string, limit int) []acpCitation {
	matches := markdownWebLink.FindAllStringSubmatch(text, -1)
	seen := map[string]bool{}
	out := make([]acpCitation, 0, len(matches))
	for _, match := range matches {
		rawURL := match[2]
		u, err := url.Parse(rawURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || seen[rawURL] {
			continue
		}
		seen[rawURL] = true
		out = append(out, acpCitation{Title: strings.TrimSpace(match[1]), URL: rawURL})
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

// acpSearchDoc renders the grounded-answer document web_search returns for
// the acp backend. The citation source names the answering agent, and the
// model key stays out when the agent reported none.
func acpSearchDoc(query string, answer service.WebAgentAnswer, citations []acpCitation) json.RawMessage {
	for i := range citations {
		citations[i].Sources = []string{"acp:" + answer.AgentID}
	}
	doc := acpSearchDocument{
		Query: query, ResultType: "grounded_answer", Answer: answer.Text, Results: citations,
		BackendAgent: acpBackendAgent{ID: answer.AgentID, Model: answer.Model},
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return json.RawMessage(`{"resultType":"grounded_answer"}`)
	}
	return raw
}
