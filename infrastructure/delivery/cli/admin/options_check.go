package admin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	appoptions "github.com/jahrulnr/nusashell/application/options"
	cliterm "github.com/jahrulnr/nusashell/infrastructure/delivery/cli/term"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// optionsCheckTimeout bounds the optional server read. It is long enough for
// the server to answer an agent probe, without letting a custom-options write
// hang indefinitely on a dead address.
const optionsCheckTimeout = 30 * time.Second

type optionsTargetKind int

const (
	optionsTargetAgent optionsTargetKind = iota + 1
	optionsTargetMedia
)

// optionsTarget is one binding whose custom picks should be checked. Label is
// the owner-facing subject ("lead agent claude"); the ids stay structured so
// the helper, not the command, owns the server endpoints.
type optionsTarget struct {
	label    string
	kind     optionsTargetKind
	id       string
	model    string
	endpoint string
	agent    valueobject.ConfigSelections
	media    map[string]any
}

func agentOptionsTarget(label, id, model string, picks valueobject.ConfigSelections) optionsTarget {
	return optionsTarget{label: label, kind: optionsTargetAgent, id: id, model: model, agent: picks}
}

func mediaOptionsTarget(label, providerID, modelID, endpoint string, values map[string]any) optionsTarget {
	return optionsTarget{label: label, kind: optionsTargetMedia, id: providerID, model: modelID, endpoint: endpoint, media: values}
}

func (t optionsTarget) hasPicks() bool {
	switch t.kind {
	case optionsTargetAgent:
		return len(t.agent) > 0
	case optionsTargetMedia:
		return len(t.media) > 0
	}
	return false
}

type optionsStatus string

const (
	optionsLive    optionsStatus = "live"
	optionsStored  optionsStatus = "stored"
	optionsSkipped optionsStatus = "skipped"
)

type optionsResult struct {
	target optionsTarget
	status optionsStatus
	reason string
	report appoptions.Report
}

// optionsCheck checks every target through the running server and writes one
// terminal line per target. It answers whether the write may proceed: the
// default is a warning-only check, while require turns an unvalidated or
// unaccepted pick into a refusal before storage is written.
func optionsCheck(stderr io.Writer, addr string, require bool, targets ...optionsTarget) bool {
	active := make([]optionsTarget, 0, len(targets))
	for _, target := range targets {
		if target.hasPicks() {
			active = append(active, target)
		}
	}
	if len(active) == 0 {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), optionsCheckTimeout)
	defer cancel()
	client, err := dialServer(ctx, addr)
	if err != nil {
		reason := optionsSkipReason(err)
		ok := true
		for _, target := range active {
			if !writeOptionsResult(stderr, optionsResult{target: target, status: optionsSkipped, reason: reason}, require) {
				ok = false
			}
		}
		return ok
	}
	defer client.close()

	agentAnswers := map[agentOptionsKey]agentOptionsAnswer{}
	mediaAnswers := map[mediaOptionsKey]mediaOptionsAnswer{}
	ok := true
	for _, target := range active {
		var result optionsResult
		switch target.kind {
		case optionsTargetAgent:
			result = checkAgentOptions(ctx, client, target, agentAnswers)
		case optionsTargetMedia:
			result = checkMediaOptions(ctx, client, target, mediaAnswers)
		default:
			result = optionsResult{target: target, status: optionsSkipped, reason: "unknown option target"}
		}
		if !writeOptionsResult(stderr, result, require) {
			ok = false
		}
	}
	return ok
}

// agentOptionsAnswer is the declaration evidence for one agent within one
// write. It is cached because a fusion may use the same agent on both sides:
// the server's first probe can store a catalog, and rereading that catalog a
// moment later must not demote the second side from live to stored.
type agentOptionsAnswer struct {
	status  optionsStatus
	reason  string
	offered []dservice.AgentOption
	ready   bool
}

type agentOptionsKey struct {
	id    string
	model string
}

func checkAgentOptions(ctx context.Context, client *serverClient, target optionsTarget, cache map[agentOptionsKey]agentOptionsAnswer) optionsResult {
	key := agentOptionsKey{id: target.id, model: target.model}
	answer, ok := cache[key]
	if !ok {
		answer = fetchAgentOptions(ctx, client, target.id, target.model)
		cache[key] = answer
	}
	result := optionsResult{target: target, status: answer.status, reason: answer.reason}
	if answer.ready {
		result.report = appoptions.ValidateAgent(answer.offered, target.agent)
	}
	return result
}

func fetchAgentOptions(ctx context.Context, client *serverClient, id, modelID string) agentOptionsAnswer {
	answer := agentOptionsAnswer{status: optionsSkipped}
	var wire struct {
		Data   []dservice.AgentOption `json:"data"`
		Status string                 `json:"status"`
		Source string                 `json:"source"`
	}
	var query url.Values
	if modelID != "" {
		query = url.Values{"modelId": {modelID}}
	}
	if err := client.call(ctx, http.MethodGet, "/api/agents/"+url.PathEscape(id)+"/options", query, nil, &wire); err != nil {
		answer.reason = "agent options unavailable: " + err.Error()
		return answer
	}
	if wire.Status != string(dservice.OptionsReady) {
		state := wire.Status
		if state == "" {
			state = "unavailable"
		}
		answer.reason = "agent options " + state
		return answer
	}
	switch dservice.OptionsSource(wire.Source) {
	case dservice.OptionsSourceSession, dservice.OptionsSourceAgentDefault:
		// This management endpoint answers before any room exists, so an
		// agent-default probe is the most current evidence it can provide.
		// Unlike the persisted catalog, it is runtime evidence rather than a
		// stored snapshot.
		answer.status = optionsLive
	case dservice.OptionsSourceCatalog:
		answer.status = optionsStored
	default:
		answer.reason = "agent options source is not declared"
		return answer
	}
	answer.offered = wire.Data
	answer.ready = true
	return answer
}

type mediaDescriptorWire struct {
	Key       string   `json:"key"`
	Type      string   `json:"type"`
	Values    []string `json:"values,omitempty"`
	Min       *float64 `json:"min,omitempty"`
	Max       *float64 `json:"max,omitempty"`
	MaxLength int      `json:"maxLength,omitempty"`
}

type mediaUnavailableWire struct {
	Key    string `json:"key"`
	Reason string `json:"reason"`
}

type mediaOptionsKey struct {
	provider string
	model    string
	endpoint string
}

// mediaOptionsAnswer is the selected endpoint's declaration evidence for one
// provider/model scope within one write.
type mediaOptionsAnswer struct {
	status      optionsStatus
	reason      string
	descriptors []valueobject.MediaOptionDescriptor
	unavailable []valueobject.UnavailableMediaOption
	ready       bool
}

func checkMediaOptions(ctx context.Context, client *serverClient, target optionsTarget, cache map[mediaOptionsKey]mediaOptionsAnswer) optionsResult {
	key := mediaOptionsKey{provider: target.id, model: target.model, endpoint: target.endpoint}
	answer, ok := cache[key]
	if !ok {
		answer = fetchMediaOptions(ctx, client, key)
		cache[key] = answer
	}
	result := optionsResult{target: target, status: answer.status, reason: answer.reason}
	if answer.ready {
		result.report = appoptions.ValidateMedia(answer.descriptors, answer.unavailable, target.media)
	}
	return result
}

func fetchMediaOptions(ctx context.Context, client *serverClient, key mediaOptionsKey) mediaOptionsAnswer {
	answer := mediaOptionsAnswer{status: optionsSkipped}
	query := url.Values{"model": {key.model}, "refresh": {"true"}}
	if key.endpoint != "" {
		query.Set("endpoint", key.endpoint)
	}
	var wire struct {
		Status      string                 `json:"status"`
		Reason      string                 `json:"reason"`
		Options     []mediaDescriptorWire  `json:"options"`
		Unavailable []mediaUnavailableWire `json:"unavailable"`
	}
	if err := client.call(ctx, http.MethodGet, "/api/providers/"+url.PathEscape(key.provider)+"/media-capabilities", query, nil, &wire); err != nil {
		answer.reason = "provider options unavailable: " + err.Error()
		return answer
	}
	if wire.Status != "ready" {
		answer.reason = "provider options " + wire.Status
		if wire.Reason != "" {
			answer.reason += ": " + wire.Reason
		}
		return answer
	}
	answer.descriptors = make([]valueobject.MediaOptionDescriptor, 0, len(wire.Options))
	for _, d := range wire.Options {
		answer.descriptors = append(answer.descriptors, valueobject.MediaOptionDescriptor{
			Key: d.Key, Kind: valueobject.MediaOptionKind(d.Type), Values: d.Values,
			Min: d.Min, Max: d.Max, MaxLength: d.MaxLength,
		})
	}
	for _, u := range wire.Unavailable {
		answer.unavailable = append(answer.unavailable, valueobject.UnavailableMediaOption{Key: u.Key, Reason: u.Reason})
	}
	answer.status = optionsLive
	answer.ready = true
	return answer
}

func optionsSkipReason(err error) string {
	if noServer, ok := errors.AsType[*noServerError](err); ok {
		return "no server at " + noServer.addr
	}
	return err.Error()
}

func writeOptionsResult(stderr io.Writer, result optionsResult, require bool) bool {
	strictRefusal := require && strictOptionsFailure(result)
	fmt.Fprintln(stderr, renderOptionsResult(result, strictRefusal))
	return !strictRefusal
}

// strictOptionsFailure applies --require-options. A non-live answer always
// fails it; once live, the application report owns which issues are blocking
// for that runtime kind.
func strictOptionsFailure(result optionsResult) bool {
	return result.status != optionsLive || result.report.HasBlocking()
}

func renderOptionsResult(result optionsResult, strictRefusal bool) string {
	subject := result.target.label + " options"
	var line string
	if result.status == optionsSkipped {
		line = fmt.Sprintf("%s skipped(%s) · not validated", subject, result.reason)
	} else {
		verb := "warning"
		if strictRefusal {
			verb = "refused"
		}
		if result.status == optionsLive && len(result.report.Issues) == 0 {
			line = fmt.Sprintf("%s ok · live · %d declared · %d applied", subject, result.report.Declared(), result.report.Applied)
		} else {
			line = fmt.Sprintf("%s %s · %s · %d declared · %d applied", subject, verb, result.status, result.report.Declared(), result.report.Applied)
			if result.status == optionsStored {
				line += " · not validated live"
			}
			if len(result.report.Issues) != 0 {
				issues := make([]string, 0, len(result.report.Issues))
				for _, issue := range result.report.Issues {
					issues = append(issues, issue.ID+"="+issue.Value+" "+issue.Detail)
				}
				line += " · " + strings.Join(issues, "; ")
			}
		}
	}
	if strictRefusal {
		line = CLIName + ": " + line + " — write refused by --require-options"
	}
	return oneTerminalLine(line)
}

func oneTerminalLine(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '\n', '\r', '\t':
			return ' '
		}
		return r
	}, cliterm.Sanitize(s))
}
