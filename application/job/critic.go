package job

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
)

// criticCallLimit bounds the provider calls one fusion critic review may make.
// When the last one still asks for tools, its calls are answered without
// execution and one final call writes the review.
const criticCallLimit = 40

// criticNoCallsLeft is the answer a critic's tool call gets once the review
// has no provider call left to run it in.
const criticNoCallsLeft = "error: no tool calls are left — write the review now"

// CritiqueInput is one fusion critic review the provider side runs.
type CritiqueInput struct {
	// ConversationID is the lead room the review serves: every leg records
	// its model call under its id, and it names the room whose project
	// gates the call.
	ConversationID string
	// Side is the fusion's critic side: a provider model and how it runs.
	Side valueobject.FusionSide
	// Checkpoint is what is reviewed: "plan" or "result".
	Checkpoint string
	// Message is what the lead asked the critic to review, complete on its
	// own.
	Message string
}

// CritiqueUserMessage is the one user message a review carries: the
// checkpoint, the working folder the critic reads in, and the lead's message.
// Both critic runtimes send it verbatim.
func CritiqueUserMessage(checkpoint, workspace, message string) string {
	return "Checkpoint: " + checkpoint + "\nWorking folder: " + workspace + "\n\n" + message
}

// Critique runs one provider-model critic review and stores nothing: the
// critic reads files and searches with the lead room's own driver, answers
// one review text, and every leg records its model call under purpose critic
// with the lead's id. Nothing is written to the lead's stored history.
func (d Deps) Critique(ctx context.Context, in CritiqueInput) (string, error) {
	lead, err := d.Convs.Load(ctx, in.ConversationID)
	if err != nil {
		return "", err
	}
	driver, err := d.environment(ctx, lead)
	if err != nil {
		return "", err
	}
	// A confined lead room confines its critic the same way a turn is
	// confined: the room's scope rules ride the context the tool gate reads.
	ctx, err = d.bindRoomScope(ctx, lead)
	if err != nil {
		return "", err
	}
	dir := TurnWorkspace(lead, driver)
	// A review is the lead's content: bind its room id so the local-models
	// gate reads the room's project and every recorded leg names the lead,
	// the way a utility call with a room does. The scratch conversation is
	// labelled with the same id and stores nothing.
	ctx = dservice.WithConversationID(ctx, in.ConversationID)
	scratch, err := aggregate.NewConversation(in.ConversationID)
	if err != nil {
		return "", err
	}
	providerID, modelID := in.Side.Binding().ProviderID(), in.Side.Binding().ModelID()
	prov, model, svc, err := d.resolveProvider(ctx, in.ConversationID, scratch, driver, providerID, modelID)
	if err != nil {
		return "", err
	}
	// A critic has no prompt or stop hook of its own; its read and search
	// calls run the owner's tool hooks (ADR-0023 §6). One snapshot serves
	// the review, falling in on the one the lead's turn bound when a review
	// runs inside it.
	ctx = d.bindHooks(ctx, in.ConversationID, model.ID(), dir, driver.Machine())
	// The fusion owns how its critic side runs: its effort and the process's
	// prompt-cache TTL, the same rule a fusion side's turns follow.
	side := in.Side
	useSelection(&model, scratch, SendOptions{}, &side, d.Config.PromptCacheTTL)
	wireModel := lead.ModelInRoom(providerID, model.ApplyUnknownContextDefaults())
	bearer, err := d.credential(ctx, prov)
	if err != nil {
		return "", err
	}
	// The tools are exactly the read-and-search surface, taken from the
	// lead room's own driver — so the review reads the same machine and
	// folders the lead works in, an SSH target included. The same list is
	// the context's allowlist, so the turn's gate refuses every other name.
	tools := make([]valueobject.ToolSchema, 0, len(dservice.CriticTools))
	for _, name := range dservice.CriticTools {
		if tool, ok := driver.Tool(name); ok {
			tools = append(tools, tool.Schema())
		}
	}
	ctx = dservice.WithToolAllowlist(ctx, dservice.CriticTools)
	ctx = dservice.WithMachine(dservice.WithWorkspaceDir(ctx, dir), driver.Machine())
	ctx = dservice.WithModelInputs(ctx, wireModel)

	scratch.SetSystemPrompt(prompt.SystemPrompt("fusion-critic"))
	scratch.SetTools(tools)
	ask, err := entity.NewMessage(enum.RoleUser, CritiqueUserMessage(in.Checkpoint, dir, in.Message))
	if err != nil {
		return "", err
	}
	scratch.Append(ask)

	// leg runs one provider leg with the bounded transient retry a turn
	// uses: only an attempt that appended nothing may be retried, and its
	// reply (or partial) lands on the scratch conversation first so the
	// next leg repeats the last one's prefix.
	leg := func() error {
		before := len(scratch.Messages())
		for attempt := 0; ; {
			reply, sendErr := svc.Send(valueobject.WithCallPurpose(ctx, enum.CallPurposeCritic), scratch, prov, bearer.Token, bearer.AccountID, wireModel, nil)
			scratch.ApplyReply(reply)
			if sendErr == nil || ctx.Err() != nil {
				return sendErr
			}
			appended := len(scratch.Messages()) > before
			callError := apperror.As(sendErr)
			status := callError.StatusCode()
			transient := status == 429 || status >= 500 || (status == 408 && callError.IsUpstream())
			if callError.Code() == "dns_not_found" {
				transient = false
			}
			if !transient || appended || attempt == len(sendRetryBackoff) {
				return sendErr
			}
			wait := sendRetryBackoff[attempt]
			var delayed interface{ RetryAfter() time.Duration }
			if errors.As(sendErr, &delayed) && delayed.RetryAfter() > wait {
				if delayed.RetryAfter() > maxRateLimitWait {
					return sendErr
				}
				wait = delayed.RetryAfter()
			}
			if perr := d.pace(ctx, enum.TurnStatusRetryWait, wait, nil); perr != nil {
				return perr
			}
			attempt++
		}
	}

	// runTool runs one tool call the review asked for: the offered schema
	// is the allowlist gate, the arguments answer to that schema, and the
	// call runs under the turn's own deadline and panic boundary. Every
	// outcome is the call's result — the review reads it and goes on.
	runTool := func(call entity.ToolCall) (out string, failed bool) {
		permitted := false
		var callSchema valueobject.ToolSchema
		for _, s := range scratch.Tools() {
			if s.Name() == call.Name() && s.CallableByAgent() && restrictedToolAllowed(ctx, s) {
				permitted = true
				callSchema = s
				break
			}
		}
		tool, registered := driver.Tool(call.Name())
		execDenied := registered && !restrictedToolAllowed(ctx, tool.Schema())
		switch {
		case !permitted || execDenied:
			return "error: tool not permitted", true
		case !registered:
			return "error: unknown tool " + call.Name(), true
		}
		if verr := callSchema.ValidateArguments(json.RawMessage(call.Input())); verr != nil {
			return fmt.Sprintf("error: invalid %s input: %v", call.Name(), verr), true
		}
		// The owner's PreToolUse hooks judge a critic's read and search calls
		// like any other tool call; only a block has an effect here
		// (ADR-0023 §6).
		if ht := hookTurnFrom(ctx); ht != nil {
			decision := ht.toolPreEvent(ctx, call.Name(), call.Input(), call.ID(), nil)
			if ctx.Err() != nil {
				return ToolFailureText(ctx.Err()), true
			}
			if decision.Block {
				return hookPreBlockedText(decision.Reason()), true
			}
		}
		deadlineCtx, stop := context.WithTimeout(ctx, toolCallDeadline)
		defer stop()
		res, err := func() (res dservice.ToolResult, err error) {
			defer func() {
				if r := recover(); r != nil {
					log := d.Log
					if log == nil {
						log = slog.Default()
					}
					log.Error("tool panicked", "conversation", in.ConversationID, "tool", call.Name(), "panic", r, "stack", string(debug.Stack()))
					err = apperror.New(500, "the tool hit an internal bug (panic); the stack trace is in the server log", fmt.Errorf("panic: %v", r))
				}
			}()
			return tool.Execute(deadlineCtx, call, nil)
		}()
		switch {
		case err == nil:
			// PostToolUse runs for the record and the log; what it adds or
			// says never reaches the review — only a block has an effect in
			// a critic (ADR-0023 §6).
			if ht := hookTurnFrom(ctx); ht != nil {
				ht.toolPostEvent(ctx, call.Name(), call.Input(), call.ID(), res.Text, nil)
			}
			return res.Text, false
		case deadlineCtx.Err() == context.DeadlineExceeded:
			return dservice.ToolCallTimeoutText, true
		default:
			return ToolFailureText(err), true
		}
	}

	// answer returns the review text of the last assistant message; an
	// empty or cut answer is a failure, never a review.
	answer := func(last *entity.Message) (string, error) {
		if last == nil || last.Role() != enum.RoleAssistant {
			return "", apperror.New(502, "the critic gave no answer", nil)
		}
		text := strings.TrimSpace(last.Content())
		if text == "" {
			return "", apperror.New(502, "the critic gave no answer", nil)
		}
		if last.FinishReason() == enum.FinishReasonLength {
			return "", apperror.New(502, "the model's answer was cut at its output limit", nil)
		}
		return text, nil
	}

	for call := 1; ; call++ {
		if err := leg(); err != nil {
			return "", err
		}
		last := scratch.Last()
		if last == nil || last.Role() != enum.RoleAssistant {
			return "", apperror.New(502, "the critic gave no answer", nil)
		}
		calls := pendingCalls(*last)
		if len(calls) == 0 {
			return answer(last)
		}
		if call >= criticCallLimit {
			// No call is left to run a tool in: every one is answered, and
			// one final provider call writes the review without executing
			// anything more.
			for _, tc := range calls {
				_ = last.SetToolOutput(tc.ID(), criticNoCallsLeft)
				_ = last.SetToolFailed(tc.ID(), true)
			}
			if err := leg(); err != nil {
				return "", err
			}
			return answer(scratch.Last())
		}
		for _, tc := range calls {
			out, failed := runTool(tc)
			_ = last.SetToolOutput(tc.ID(), out)
			_ = last.SetToolFailed(tc.ID(), failed)
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}
}
