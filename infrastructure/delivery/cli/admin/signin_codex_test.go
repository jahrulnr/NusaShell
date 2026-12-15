package admin

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestDeviceAuthorizerForChatGPTOnly(t *testing.T) {
	seam := deviceAuthorizerFor(t.TempDir())

	chatgpt, err := aggregate.NewProvider("cg", "ChatGPT", "https://chatgpt.com/backend-api/codex", enum.StyleResponses)
	if err != nil {
		t.Fatal(err)
	}
	if auth, ok := seam(&chatgpt); !ok || auth == nil {
		t.Fatal("deviceAuthorizerFor refused the ChatGPT-plan endpoint")
	}

	openai, err := aggregate.NewProvider("oai", "OpenAI", "https://api.openai.com/v1", enum.StyleResponses)
	if err != nil {
		t.Fatal(err)
	}
	if auth, ok := seam(&openai); ok || auth != nil {
		t.Fatal("deviceAuthorizerFor answered for api.openai.com")
	}
}
