package admin

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// fakeCodexLogin writes a stand-in for `codex login --device-auth`: it
// prints the device banner and then waits, like the real binary does while
// the owner signs in.
func fakeCodexLogin(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "codex")
	script := "#!/bin/sh\n" +
		"printf '%s\\n' 'Open https://auth.openai.com/codex/device in your browser.' 'Enter this one-time code:' 'TEST-CODE-1'\n" +
		"sleep 30\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// The seam must hand Start and Poll the same authorizer: a fresh one per
// call leaves Poll's runs map empty and refuses every sign-in on the first
// poll. PollSignIn asks the seam again, so the test does too.
func TestDeviceAuthorizerSharesRunsBetweenStartAndPoll(t *testing.T) {
	fake := fakeCodexLogin(t)
	seam := deviceAuthorizerFor(t.TempDir(), func(string) (string, error) { return fake, nil })

	provider, err := aggregate.NewProvider("cg", "ChatGPT", "https://chatgpt.com/backend-api/codex", enum.StyleResponses)
	if err != nil {
		t.Fatal(err)
	}

	starter, ok := seam(&provider)
	if !ok {
		t.Fatal("seam refused the ChatGPT-plan endpoint")
	}
	dc, err := starter.Start(context.Background(), &provider)
	if err != nil {
		t.Fatal(err)
	}
	if dc.UserCode != "TEST-CODE-1" {
		t.Fatalf("UserCode = %q", dc.UserCode)
	}

	poller, ok := seam(&provider)
	if !ok {
		t.Fatal("seam refused the ChatGPT-plan endpoint on poll")
	}
	dp, err := poller.Poll(context.Background(), &provider, dc)
	if err != nil {
		t.Fatalf("Poll = %v, want pending", err)
	}
	if !dp.Pending {
		t.Fatal("Poll must be pending while the login process runs")
	}
}

func TestDeviceAuthorizerForChatGPTOnly(t *testing.T) {
	seam := deviceAuthorizerFor(t.TempDir(), func(string) (string, error) { return "", os.ErrNotExist })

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
