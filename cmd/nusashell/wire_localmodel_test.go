package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The local-models-only gate (ADR-0021) works only if every adapter the
// composition hands out is the gate-decorated one. This guard reads
// wire.go's source: a new unwrapped assignment — a services[...] entry, a
// media adapter, the decision service, the agent runtime — fails here.
// Offline engines (Options, Offline, OfflineTranscriber) are exempt by
// design: they never leave the machine.
func TestWireHandsOutOnlyGateWrappedAdapters(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("wire.go"))
	if err != nil {
		t.Fatalf("read wire.go: %v", err)
	}
	text := string(src)

	// Every text-style service registration must wrap with applocalmodel.
	for _, m := range regexp.MustCompile(`services\[enum\.Style\w+\]\s*=\s*([^\n]+)`).FindAllStringSubmatch(text, -1) {
		if !strings.HasPrefix(strings.TrimSpace(m[1]), "applocalmodel.TextModel(") {
			t.Errorf("services entry is not gate-wrapped: %s", strings.TrimSpace(m[1]))
		}
	}
	if len(regexp.MustCompile(`services\[enum\.Style\w+\]\s*=`).FindAllString(text, -1)) == 0 {
		t.Error("no services[...] registrations found — the guard is looking at the wrong shape")
	}

	// The media adapters literal: every model port field must be wrapped.
	adapters := regexp.MustCompile(`(?s)appmedia\.Adapters\{(.*?)\n\t\},`).FindStringSubmatch(text)
	if adapters == nil {
		t.Fatal("appmedia.Adapters literal not found — update this guard")
	}
	for _, field := range []string{"Embedding", "Rerank", "Image", "Speech", "Transcription", "Video", "Music", "Description"} {
		m := regexp.MustCompile(`(?m)^\s*` + field + `:\s*([^,\n]+)`).FindStringSubmatch(adapters[1])
		if m == nil {
			t.Errorf("media adapter %s not found — update this guard", field)
			continue
		}
		if !strings.HasPrefix(strings.TrimSpace(m[1]), "applocalmodel."+field+"(") {
			t.Errorf("media adapter %s is not gate-wrapped: %s", field, strings.TrimSpace(m[1]))
		}
	}

	// Singleton services that call a model.
	if !regexp.MustCompile(`(?m)^\s*decision\s*:?=\s*applocalmodel\.Decision\(`).MatchString(text) {
		t.Error("decision service is not gate-wrapped")
	}
	if !regexp.MustCompile(`(?m)^\s*agentRuntime\s*:?=\s*applocalmodel\.Agent\(`).MatchString(text) {
		t.Error("agentRuntime is not gate-wrapped (the Quota-only raw runtime is a separate variable)")
	}

	// The gate itself must be built from the live project repo, the
	// conversation repo, and the forwarding probe.
	if !regexp.MustCompile(`localGate\s*:?=\s*applocalmodel\.New\(`).MatchString(text) {
		t.Error("localGate is not built with applocalmodel.New")
	}
	if !regexp.MustCompile(`forwarding\.New\(`).MatchString(text) {
		t.Error("no forwarding probe wired into the gate")
	}
}
