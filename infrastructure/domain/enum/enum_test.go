package enum

import "testing"

// Parse* roundtrips pin the persisted string forms and reject unknowns.
func TestParseRoundtrips(t *testing.T) {
	ok := func(name string, v interface{ String() string }, found bool) {
		if !found {
			t.Fatalf("%s: parse of %q failed", name, v.String())
		}
	}
	for _, v := range []Role{RoleSystem, RoleUser, RoleDeveloper, RoleAssistant} {
		got, found := ParseRole(v.String())
		ok("Role", v, found)
		_ = got
	}
	for _, v := range []Style{StyleCompletion, StyleResponses, StyleMessages} {
		if _, f := ParseStyle(v.String()); !f {
			t.Fatalf("Style %q not parsed", v)
		}
	}
	for _, v := range []CredentialKind{CredentialNone, CredentialAPIKey, CredentialOAuth, CredentialCloudIdentity} {
		if got, f := ParseCredentialKind(v.String()); !f || got != v {
			t.Fatalf("CredentialKind %q roundtrip failed", v)
		}
	}
	if _, f := ParseCredentialKind("cloud-init"); f {
		t.Fatal("ParseCredentialKind accepted an unknown kind")
	}
	for _, v := range []Tooltype{TooltypeOrigin, TooltypeDelegated} {
		if got, f := ParseTooltype(v.String()); !f || got != v {
			t.Fatalf("Tooltype %q roundtrip failed", v)
		}
	}
	for _, v := range []ToolPermission{ToolPermissionSystem, ToolPermissionAgent, ToolPermissionGeneral} {
		if got, f := ParseToolPermission(v.String()); !f || got != v {
			t.Fatalf("ToolPermission %q roundtrip failed", v)
		}
	}
	for _, v := range []TurnOriginKind{TurnOriginWeb, TurnOriginChannel, TurnOriginAutomation, TurnOriginConversation, TurnOriginContinue} {
		if got, f := ParseTurnOriginKind(v.String()); !f || got != v {
			t.Fatalf("TurnOriginKind %q roundtrip failed", v)
		}
	}
	for _, v := range []LLMUserType{LLMUserTypeOrigin, LLMUserTypeSystem, LLMUserTypeCompaction, LLMUserTypeRelay, LLMUserTypeEvent, LLMUserTypeHarness, LLMUserTypeDispatch} {
		if got, f := ParseLLMUserType(v.String()); !f || got != v {
			t.Fatalf("LLMUserType %q roundtrip failed", v)
		}
	}
	for _, v := range []LLMUserType{"", LLMUserTypeOrigin, LLMUserTypeDispatch} {
		if !v.OwnerSide() {
			t.Fatalf("%q is owner-side", v)
		}
	}
	for _, v := range []LLMUserType{LLMUserTypeRelay, LLMUserTypeEvent, LLMUserTypeHarness, LLMUserTypeSystem} {
		if v.OwnerSide() {
			t.Fatalf("%q is not owner-side", v)
		}
	}
	for _, v := range []InterruptCause{InterruptCauseRestart, InterruptCauseDied, InterruptCauseUser, InterruptCauseCallerGone, InterruptCauseTransient, InterruptCauseNoAnswer} {
		if got, f := ParseInterruptCause(v.String()); !f || got != v {
			t.Fatalf("InterruptCause %q roundtrip failed", v)
		}
	}
	for _, v := range []AutoContinue{AutoContinueInherit, AutoContinueOn, AutoContinueOff} {
		if got, f := ParseAutoContinue(v.String()); !f || got != v {
			t.Fatalf("AutoContinue %q roundtrip failed", v)
		}
	}
	for _, v := range []FinishReason{FinishReasonStop, FinishReasonToolCalls, FinishReasonLength, FinishReasonContentFilter, FinishReasonInterrupted} {
		if got, f := ParseFinishReason(v.String()); !f || got != v {
			t.Fatalf("FinishReason %q roundtrip failed", v)
		}
	}
}

// Provider identity branches wire behavior — OpenCode's session header
// carries a conversation id to the endpoint's host. A substring match
// cannot be that gate: a lookalike host (notopencode.ai), a sibling
// subdomain of an unrelated domain (openrouter.ai.evil.com), or the
// provider string appearing in a URL path all contain the literal but
// are different origins — matching them sends provider-scoped headers
// and quirks to the wrong host.
func TestMatchesEndpointMatchesHostOnly(t *testing.T) {
	truthy := []struct {
		p ProviderHost
		e string
	}{
		{OpenRouter, "https://openrouter.ai/api/v1"},
		{OpenRouter, "HTTPS://OPENROUTER.AI/"}, // DNS hosts are case-insensitive
		{OpenAI, "https://api.openai.com/v1/chat/completions"},
	}
	for _, c := range truthy {
		if !c.p.MatchesEndpoint(c.e) {
			t.Fatalf("%s must match %q", c.p, c.e)
		}
	}
	falsy := []struct {
		p ProviderHost
		e string
	}{
		{OpenCode, "https://notopencode.ai/v1"},                 // host suffix ≠ host
		{OpenCode, "https://opencode.ai.evil.example.com"},      // subdomain of a foreign domain
		{OpenRouter, "https://prov.corp.example/openrouter.ai"}, // provider string in the path
		{OpenRouter, "https://openrouter.ai.proxy.internal"},
	}
	for _, c := range falsy {
		if c.p.MatchesEndpoint(c.e) {
			t.Fatalf("%s must not match %q — identity is the host, not a substring", c.p, c.e)
		}
	}
}

// Older callers parse persisted provider ids; unknown values must fail
// the parse rather than mint a provider.
func TestParseProviderHostRejectsUnknown(t *testing.T) {
	for _, v := range []ProviderHost{OpenAI, OpenRouter, OpenCode, Anthropic, Deepseek, Gemini, GLM, TokenRouter, NanoGPT, NanoGPTAPI, Venice, PPQ, Mistral, Meta, MiniMax} {
		if _, ok := ParseProviderHost(v.String()); !ok {
			t.Fatalf("ParseProviderHost(%q) rejected a known provider", v)
		}
	}
	if _, ok := ParseProviderHost("bogus"); ok {
		t.Fatal("ParseProvider accepted an unknown provider")
	}
}

func TestParseRoundtripsRemaining(t *testing.T) {
	for _, v := range []TurnEventKind{TurnEventDelta, TurnEventReasoning, TurnEventReasoningSummary, TurnEventToolCall, TurnEventToolOutput, TurnEventFinished, TurnEventError, TurnEventContext} {
		if got, f := ParseTurnEventKind(v.String()); !f || got != v {
			t.Fatalf("TurnEventKind %q roundtrip failed", v)
		}
	}
	for _, v := range []Effort{EffortDefault, EffortNone, EffortMinimal, EffortLow, EffortMedium, EffortHigh, EffortXHigh, EffortMax} {
		if got, f := ParseEffort(v.String()); !f || got != v {
			t.Fatalf("Effort %q roundtrip failed", v)
		}
	}
	for _, v := range []ModelType{ModelTypeText, ModelTypeTextSpeech, ModelTypeEmbedding, ModelTypeVideo, ModelTypeImage, ModelTypeSpeech, ModelTypeTranscription, ModelTypeAudio, ModelTypeMusic, ModelTypeRerank, ModelTypeDecision, ModelTypeRealtime} {
		if got, f := ParseModelType(v.String()); !f || got != v {
			t.Fatalf("ModelType %q roundtrip failed", v)
		}
	}
	for _, v := range []ModelOrigin{ModelOriginOwner, ModelOriginAPI} {
		if got, f := ParseModelOrigin(v.String()); !f || got != v {
			t.Fatalf("ModelOrigin %q roundtrip failed", v)
		}
	}
	for _, v := range []TypeSource{TypeSourceOwner, TypeSourceCatalog} {
		if got, f := ParseTypeSource(v.String()); !f || got != v {
			t.Fatalf("TypeSource %q roundtrip failed", v)
		}
	}
	for _, v := range []Modality{ModalityText, ModalityImage, ModalityAudio, ModalityVideo, ModalityFile} {
		if got, f := ParseModality(v.String()); !f || got != v {
			t.Fatalf("Modality %q roundtrip failed", v)
		}
	}

	if _, f := ParseRole("bogus"); f {
		t.Fatal("unknown value must not parse")
	}
}

func TestEffortIsUnset(t *testing.T) {
	if !Effort("").IsUnset() || !EffortDefault.IsUnset() {
		t.Fatal("empty and default must be unset")
	}
	if EffortHigh.IsUnset() {
		t.Fatal("high must not be unset")
	}
}

func TestParseNoticeSeverity(t *testing.T) {
	for in, want := range map[string]NoticeSeverity{
		"info": NoticeInfo, "warning": NoticeWarning, "warn": NoticeWarning,
		"error": NoticeError, "fatal": NoticeError, "": NoticeInfo, "whatever": NoticeInfo,
	} {
		if got := ParseNoticeSeverity(in); got != want {
			t.Errorf("%q = %q, want %q", in, got, want)
		}
	}
	for _, v := range []TurnEventKind{TurnEventNotice, TurnEventTitle, TurnEventMedia} {
		if got, ok := ParseTurnEventKind(v.String()); !ok || got != v {
			t.Errorf("TurnEventKind %q does not round-trip", v)
		}
	}
}

func TestParseCallPurposeMedia(t *testing.T) {
	for _, v := range []CallPurpose{
		CallPurposeTurn, CallPurposeCompact, CallPurposeTitle, CallPurposeGuard, CallPurposeUtility,
		CallPurposeHello, CallPurposeCommitMessage, CallPurposeEnhance, CallPurposeMemory, CallPurposeAgentSearch,
		CallPurposeImage, CallPurposeVideo, CallPurposeSpeech, CallPurposeTranscription, CallPurposeMusic,
	} {
		if got, ok := ParseCallPurpose(v.String()); !ok || got != v {
			t.Errorf("CallPurpose %q does not round-trip", v)
		}
	}
	if _, ok := ParseCallPurpose("bogus"); ok {
		t.Error("ParseCallPurpose accepted an unknown purpose")
	}
}

func TestParseLearnedKind(t *testing.T) {
	for _, v := range []LearnedKind{LearnedKindAbout, LearnedKindStyle} {
		if got, ok := ParseLearnedKind(v.String()); !ok || got != v {
			t.Errorf("LearnedKind %q does not round-trip", v)
		}
	}
	for _, bad := range []string{"", "trait", "ABOUT"} {
		if _, ok := ParseLearnedKind(bad); ok {
			t.Errorf("ParseLearnedKind accepted %q", bad)
		}
	}
}
