package valueobject

import (
	"regexp"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// ModelRecord is what the public model database declares about one model.
type ModelRecord struct {
	Inputs   []enum.Modality `json:"inputs"`
	Released string          `json:"released,omitempty"` // YYYY-MM-DD
}

// ModelDatabase is a snapshot of the public model database, keyed by the
// lower-cased "provider/model" id.
type ModelDatabase struct {
	FetchedAt time.Time              `json:"fetchedAt"`
	Models    map[string]ModelRecord `json:"models"`
}

// claudeFamily names the bare model names that resolve only inside the
// anthropic vendor prefix: the newest release wins, never another vendor's
// entry for the same word.
var claudeFamily = map[string]bool{
	"opus": true, "sonnet": true, "haiku": true, "fable": true,
}

// vendorPrefix maps a model-name prefix to the vendor key models.dev files
// it under. Only these prefixes resolve a bare name to a vendor entry.
var vendorPrefix = []struct {
	prefix string
	vendor string
}{
	{"claude-", "anthropic"},
	{"gpt-", "openai"},
	{"gemini-", "google"},
	{"grok-", "xai"},
	{"kimi-", "moonshotai"},
	{"glm-", "zai"},
	{"deepseek-", "deepseek"},
	{"muse-", "meta"},
}

// effortSuffixes are the reasoning-effort markers a caller may append to a
// model id; the bare id underneath is what the database knows.
var effortSuffixes = []string{"-low", "-medium", "-high", "-xhigh", "-max"}

// Resolve finds the record for a model id as a provider or an agent spells
// it. match is the record's model id, without its provider prefix.
func (d ModelDatabase) Resolve(modelID string) (match string, record ModelRecord, ok bool) {
	id := strings.ToLower(strings.TrimSpace(modelID))
	// One trailing "[...]" group is caller syntax (context, effort, fast),
	// never part of the model's name.
	if i := strings.LastIndex(id, "["); i >= 0 && strings.HasSuffix(id, "]") {
		id = strings.TrimSpace(id[:i])
	}
	if id == "" {
		return "", ModelRecord{}, false
	}
	if rec, found := d.Models[id]; found {
		return matchOf(id), rec, true
	}
	name := id
	if i := strings.LastIndex(id, "/"); i >= 0 {
		name = id[i+1:]
	}
	if claudeFamily[name] {
		key, rec, found := d.newestClaude(name)
		if !found {
			return "", ModelRecord{}, false
		}
		return matchOf(key), rec, true
	}
	if key, rec, found := d.vendorEntry(id, name); found {
		return matchOf(key), rec, true
	}
	// An effort suffix rides on the id a caller spells; the model under it
	// is what the database lists. Try the exact key and the vendor entry
	// once more on the stripped id.
	for _, suffix := range effortSuffixes {
		stripped, cut := strings.CutSuffix(id, suffix)
		if !cut {
			continue
		}
		if rec, found := d.Models[stripped]; found {
			return matchOf(stripped), rec, true
		}
		sname := stripped
		if i := strings.LastIndex(stripped, "/"); i >= 0 {
			sname = stripped[i+1:]
		}
		if key, rec, found := d.vendorEntry(stripped, sname); found {
			return matchOf(key), rec, true
		}
		break
	}
	return "", ModelRecord{}, false
}

// matchOf is the model id a database key carries without its provider
// prefix.
func matchOf(key string) string {
	if i := strings.Index(key, "/"); i >= 0 {
		return key[i+1:]
	}
	return key
}

// newestClaude picks the anthropic claude-<name> record with the greatest
// Released date; ties go to the shortest key, then the lexicographically
// greatest one.
func (d ModelDatabase) newestClaude(name string) (string, ModelRecord, bool) {
	re := regexp.MustCompile(`^anthropic/claude-(` + name + `-.*|[0-9-]+-` + name + `.*)$`)
	var best string
	var bestRec ModelRecord
	for key, rec := range d.Models {
		if !re.MatchString(key) {
			continue
		}
		if best == "" || rec.Released > bestRec.Released ||
			(rec.Released == bestRec.Released && (len(key) < len(best) ||
				(len(key) == len(best) && key > best))) {
			best, bestRec = key, rec
		}
	}
	return best, bestRec, best != ""
}

// vendorEntry resolves a bare or prefixed name to its vendor's entry:
// "<vendor>/<name>" must exist as a key.
func (d ModelDatabase) vendorEntry(id, name string) (string, ModelRecord, bool) {
	for _, v := range vendorPrefix {
		if !strings.HasPrefix(name, v.prefix) {
			continue
		}
		key := v.vendor + "/" + name
		if rec, found := d.Models[key]; found {
			return key, rec, true
		}
		return "", ModelRecord{}, false
	}
	return "", ModelRecord{}, false
}
