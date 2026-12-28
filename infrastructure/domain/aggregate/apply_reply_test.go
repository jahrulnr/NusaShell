package aggregate

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func mustUsage(t *testing.T, in, cacheRead, cacheWrite, out int) valueobject.Usage {
	t.Helper()
	u, err := valueobject.NewUsage(in, cacheRead, cacheWrite, out)
	if err != nil {
		t.Fatalf("NewUsage: %v", err)
	}
	return u
}

// One reply carries the three things a text-model attempt answers —
// message, usage, cache refusal — and ApplyReply records all of them.
func TestApplyReplyRecordsEveryField(t *testing.T) {
	conv := mustConv(t)
	greeting, err := entity.NewMessage(enum.RoleAssistant, "hello")
	if err != nil {
		t.Fatal(err)
	}
	greeting.SetFinishReason(enum.FinishReasonStop)
	usage := mustUsage(t, 10, 4, 2, 5)

	conv.ApplyReply(entity.TextReply{Message: &greeting, Usage: usage, PromptCacheRejected: true})

	msgs := conv.Messages()
	if len(msgs) != 1 || msgs[0].Role() != enum.RoleAssistant || msgs[0].Content() != "hello" || msgs[0].FinishReason() != enum.FinishReasonStop {
		t.Fatalf("messages = %+v, want the appended assistant reply", msgs)
	}
	if conv.Usage() != usage {
		t.Fatalf("usage = %+v, want %+v", conv.Usage(), usage)
	}
	if !conv.PromptCacheRejected() {
		t.Fatal("prompt cache refusal not recorded")
	}
}

// A reply that kept no message still bills: the refused answer and the
// canceled attempt both reach the conversation as usage beside no message.
func TestApplyReplyWithoutMessageRecordsUsage(t *testing.T) {
	conv := mustConv(t)
	usage := mustUsage(t, 7, 0, 0, 3)

	conv.ApplyReply(entity.TextReply{Usage: usage})

	if len(conv.Messages()) != 0 {
		t.Fatalf("messages = %d, want none appended", len(conv.Messages()))
	}
	if conv.Usage() != usage {
		t.Fatalf("usage = %+v, want %+v", conv.Usage(), usage)
	}
}

// The refusal is sticky for the rest of the turn: a later reply that did
// not carry it must not clear what an earlier attempt proved.
func TestApplyReplyKeepsRefusalSet(t *testing.T) {
	conv := mustConv(t)
	first := mustUsage(t, 10, 0, 0, 4)
	second := mustUsage(t, 12, 0, 0, 6)

	conv.ApplyReply(entity.TextReply{Usage: first, PromptCacheRejected: true})
	conv.ApplyReply(entity.TextReply{Usage: second})

	if !conv.PromptCacheRejected() {
		t.Fatal("a later reply cleared the cache refusal")
	}
	want := first.Add(second)
	if conv.Usage() != want {
		t.Fatalf("usage = %+v, want both attempts' %+v", conv.Usage(), want)
	}
}

// An empty reply — an attempt that answered nothing at all — leaves the
// conversation exactly as it was.
func TestApplyReplyEmptyIsANoOp(t *testing.T) {
	conv := mustConv(t)
	user, err := entity.NewMessage(enum.RoleUser, "hi")
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(user)

	conv.ApplyReply(entity.TextReply{})

	if len(conv.Messages()) != 1 || conv.Messages()[0].Content() != "hi" {
		t.Fatalf("messages = %+v, want only the user message", conv.Messages())
	}
	if conv.Usage() != (valueobject.Usage{}) {
		t.Fatalf("usage = %+v, want zero", conv.Usage())
	}
	if conv.PromptCacheRejected() {
		t.Fatal("empty reply flipped the cache refusal")
	}
}
