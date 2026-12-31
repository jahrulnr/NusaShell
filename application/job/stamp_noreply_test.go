package job

import (
	"slices"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func lastAssistant(conv *aggregate.Conversation) entity.Message {
	msgs := conv.Messages()
	for _, msg := range slices.Backward(msgs) {
		if msg.Role() == enum.RoleAssistant {
			return msg
		}
	}
	return entity.Message{}
}

func TestStampNoReplyChannelSend(t *testing.T) {
	dir := t.TempDir()
	svc := &guardTurn{steps: []func(*aggregate.Conversation){reply(valueobject.NoReply)}}
	d := contactJobDeps(t, svc, &fakeContactAccess{adm: admittedContact(contactRules(dir))}, dir)
	job := guardSendJob(d, "👍", channelOpts(), nil, nil)
	if err := runGuardSend(t, job); err != nil {
		t.Fatal(err)
	}
	conv := guardMessages(t, d, "room")
	m := lastAssistant(conv)
	if !m.NoReply() {
		t.Fatal("channel NO_REPLY should stamp noReply")
	}
	if job.ChannelReply == nil || !job.ChannelReply.Silent() {
		t.Fatalf("channel fact = %+v", job.ChannelReply)
	}
}

func TestStampNoReplyWebTurn(t *testing.T) {
	svc := &guardTurn{steps: []func(*aggregate.Conversation){reply(valueobject.NoReply)}}
	d := hydrationDeps(t, svc)
	conv := seedRoom(t, d.Convs, "room", "hi")
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}); err != nil {
		t.Fatal(err)
	}
	if lastAssistant(conv).NoReply() {
		t.Fatal("web turn that says NO_REPLY stays a normal message")
	}
}

func TestStampNoReplyEventTurn(t *testing.T) {
	svc := &guardTurn{steps: []func(*aggregate.Conversation){reply(valueobject.NoReply)}}
	d := hydrationDeps(t, svc)
	conv := seedRoom(t, d.Convs, "room", "hi")
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: "disk"}
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, origin); err != nil {
		t.Fatal(err)
	}
	if !lastAssistant(conv).NoReply() {
		t.Fatal("event NO_REPLY should stamp noReply")
	}
}

func TestStampNoReplyHeartbeatEventNotNoReply(t *testing.T) {
	svc := &guardTurn{steps: []func(*aggregate.Conversation){reply(valueobject.QuietReply)}}
	d := hydrationDeps(t, svc)
	conv := seedRoom(t, d.Convs, "room", "hi")
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: valueobject.EventSourceHeartbeat}
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, origin); err != nil {
		t.Fatal(err)
	}
	if lastAssistant(conv).NoReply() {
		t.Fatal("heartbeat HEARTBEAT_OK is not noReply on an event turn")
	}
}

func agentNoReplyParts(beforeTool string) func(*aggregate.Conversation) {
	return func(conv *aggregate.Conversation) {
		m, _ := entity.NewMessage(enum.RoleAssistant, beforeTool+valueobject.NoReply)
		call, _ := entity.NewToolCall("call_read", "read_file", "{}", enum.TooltypeOrigin)
		_ = m.AddToolCall(call)
		parts := []entity.MessagePart{}
		if beforeTool != "" {
			parts = append(parts, entity.MessagePart{Kind: entity.MessagePartText, Text: beforeTool})
		}
		parts = append(parts,
			entity.MessagePart{Kind: entity.MessagePartToolCall, ToolCallID: call.ID()},
			entity.MessagePart{Kind: entity.MessagePartText, Text: valueobject.NoReply},
		)
		m.SetParts(parts)
		m.SetFinishReason(enum.FinishReasonStop)
		conv.Append(m)
	}
}

func TestStampNoReplyAgentChannelSend(t *testing.T) {
	for name, before := range map[string]string{"tool": "", "text": "Checking."} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			rt := &guardAgent{steps: []func(*aggregate.Conversation){agentNoReplyParts(before)}}
			d, conv := acpGuardDeps(t, rt, "room-acp-noreply-"+name, dir, valueobject.GuardCheckpoints{})
			job := guardSendJob(d, "👍", channelOpts(), nil, nil)
			job.Bind(conv.ID(), nil)
			job.Opts.Agent = "claude"
			if err := runGuardSend(t, job); err != nil {
				t.Fatal(err)
			}
			stored := guardMessages(t, d, conv.ID())
			if !lastAssistant(stored).NoReply() {
				t.Fatal("agent channel NO_REPLY should stamp noReply")
			}
		})
	}
}

func TestStampNoReplyResumeChannelFromWebAPI(t *testing.T) {
	dir := t.TempDir()
	svc := &guardTurn{steps: []func(*aggregate.Conversation){reply(valueobject.NoReply)}}
	d := contactJobDeps(t, svc, &fakeContactAccess{adm: admittedContact(contactRules(dir))}, dir)
	line, err := entity.NewUserMessage(valueobject.UserInput{Text: "contact asks", Chat: channelSource()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Convs.AppendMessage(t.Context(), "room", line); err != nil {
		t.Fatal(err)
	}
	setOutcome(t, d, "failed", true)
	j, surface := resumeJob(t, d)
	if err := j.Execute(t.Context()); err != nil {
		t.Fatal(err)
	}
	stored := guardMessages(t, d, "room")
	if !lastAssistant(stored).NoReply() {
		t.Fatal("resumed channel NO_REPLY should stamp noReply")
	}
	fact := surface.last(t)
	if fact.Channel == nil || !fact.Channel.Silent() {
		t.Fatalf("channel fact = %+v, want silent", fact.Channel)
	}
}

func TestStampNoReplyResumeChannelFromWebAgent(t *testing.T) {
	dir := t.TempDir()
	rt := &guardAgent{steps: []func(*aggregate.Conversation){reply(valueobject.NoReply)}}
	d, conv := acpGuardDeps(t, rt, "room-acp-resume", dir, valueobject.GuardCheckpoints{})
	line, err := entity.NewUserMessage(valueobject.UserInput{Text: "contact asks", Chat: channelSource()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Convs.AppendMessage(t.Context(), conv.ID(), line); err != nil {
		t.Fatal(err)
	}
	loaded, err := d.Convs.Load(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	loaded.Fail(valueobject.TurnFailure{Message: "agent down", At: loaded.Messages()[0].CreatedAt()})
	if err := d.Convs.Save(t.Context(), loaded); err != nil {
		t.Fatal(err)
	}
	surface := &factSurface{turnID: "t_1"}
	d.TurnSurface = surface
	j := &Resume{Deps: d, Ctx: t.Context(), Opts: SendOptions{Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, Agent: "claude"}}
	j.Bind(conv.ID(), nil)
	if err := j.Execute(t.Context()); err != nil {
		t.Fatal(err)
	}
	stored := guardMessages(t, d, conv.ID())
	if !lastAssistant(stored).NoReply() {
		t.Fatal("agent resume channel NO_REPLY should stamp noReply")
	}
	fact := surface.last(t)
	if fact.Channel == nil || !fact.Channel.Silent() {
		t.Fatalf("channel fact = %+v, want silent", fact.Channel)
	}
}
