package enum

import "strings"

// ModelLineage names the maker's line a model belongs to, whichever provider
// serves it: "gpt-6.2-sol", "openai/gpt-6.2-sol", and "cx/gpt-6.2-sol-high"
// are one lineage. It decides which working notes join the system prompt, so
// only a line that needs its own notes has a constant; every other model is
// the empty lineage.
type ModelLineage string

// LineageGPT is OpenAI's hosted GPT line. The open-weight gpt-oss models are
// a different line and stay out.
const LineageGPT ModelLineage = "gpt"

func (l ModelLineage) String() string { return string(l) }

// ModelLineageOf reads the lineage from a model id. The provider prefix
// carries no meaning here: only the id's last path segment decides.
func ModelLineageOf(modelID string) ModelLineage {
	name := strings.ToLower(modelID[strings.LastIndexByte(modelID, '/')+1:])
	if strings.HasPrefix(name, "gpt-") && !strings.HasPrefix(name, "gpt-oss") {
		return LineageGPT
	}
	return ""
}
