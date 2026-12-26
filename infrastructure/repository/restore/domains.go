package reporestore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoautomation "github.com/jahrulnr/nusashell/infrastructure/repository/automation"
	repochannel "github.com/jahrulnr/nusashell/infrastructure/repository/channel"
	repomcpserver "github.com/jahrulnr/nusashell/infrastructure/repository/mcpserver"
	repomemory "github.com/jahrulnr/nusashell/infrastructure/repository/memory"
	repoproject "github.com/jahrulnr/nusashell/infrastructure/repository/project"
)

// ExtendDomainInput carries everything MergeDomains needs: the staged
// domains/ folder of a scoped archive (unused when SourceDB is set), a
// migrated private copy of the archive's nusashell.db when the archive
// was whole (nil for a scoped archive), a migrated private copy of the
// target's nusashell.db — never the live one — the target's vault for
// credential-carrying documents, and which selections the restore
// carries. Credentials only unlocks values a scoped document itself
// carries; a whole-source merge never writes the vault here — that is
// the vault merge's job, invoked separately by composition.
type ExtendDomainInput struct {
	DocumentsDir  string
	SourceDB      *sql.DB
	TargetDB      *sql.DB
	TargetSecrets drepo.SecretStore
	Settings      bool
	Memory        bool
	Credentials   bool
}

// The staged document names inside DocumentsDir — the same files a
// scoped backup writes under domains/ (repobackup's doc* constants).
const (
	domainDocProjects        = "projects.json"
	domainDocAutomations     = "automations.json"
	domainDocMCPServers      = "mcp_servers.json"
	domainDocChannelSettings = "channel_settings.json"
	domainDocMemories        = "memories.json"
)

// runtimeChannelSettingsKey is the channel_settings row a channel uses
// for runtime state, not owner settings — telegram's update cursor.
// Documents() exports every row, so the merge must skip it even when the
// archive carries it.
const runtimeChannelSettingsKey = "telegram.offset"

// domainSources is one selection's worth of records, hydrated, ready to
// write — loaded either from the archive's database copy or from its
// staged documents, never mixed.
type domainSources struct {
	projects    []aggregate.Project
	automations []aggregate.Automation
	mcp         []mcpMergeRecord
	channels    []drepo.ChannelSettingsEntry
	memories    []*aggregate.Memory
}

// mcpMergeRecord is one server definition plus whether its env/header
// values may be written to the vault.
type mcpMergeRecord struct {
	srv        *aggregate.MCPServer
	withValues bool
}

// MergeDomains merges the selected domain content of a restore archive
// into offline working copies and reports how many records each domain
// key received: projects, automations, mcp_servers, channel_settings,
// memories. With SourceDB set the definitions come from the archive's
// own database through the owning repositories' lists — automation runs,
// memory proposals and embeddings, channel links, auth and sessions are
// never read. Without it the staged domain documents are decoded and
// hydrated through the aggregates' own constructors. Records overwrite
// by id in place; a name that belongs to a different id fails the merge
// rather than guessing at identity.
func MergeDomains(ctx context.Context, in ExtendDomainInput) (map[string]int, error) {
	counts := map[string]int{
		"projects":         0,
		"automations":      0,
		"mcp_servers":      0,
		"channel_settings": 0,
		"memories":         0,
	}
	if in.TargetDB == nil {
		return nil, errors.New("domain merge requires a target database")
	}
	var src *domainSources
	var err error
	if in.SourceDB != nil {
		src, err = loadDomainSourcesFromDB(ctx, in)
	} else {
		src, err = loadDomainSourcesFromDocuments(in.DocumentsDir, in)
	}
	if err != nil {
		return nil, err
	}
	projects := repoproject.New(in.TargetDB)
	automations := repoautomation.New(in.TargetDB)
	secrets := in.TargetSecrets
	if secrets == nil {
		secrets = emptySecrets{}
	}
	mcpServers := repomcpserver.New(in.TargetDB, secrets)
	mcpNames := repomcpserver.New(in.TargetDB, emptySecrets{})
	channels := repochannel.New(in.TargetDB)
	memories := repomemory.New(in.TargetDB)

	// Preflight the two uniqueness rules a merge can violate before any
	// row is written: an MCP name belongs to one server id, and a live
	// memory name to one memory id inside its scope.
	needsSecrets := false
	for _, rec := range src.mcp {
		if rec.withValues {
			needsSecrets = true
		}
	}
	if needsSecrets && in.TargetSecrets == nil {
		return nil, errors.New("domain merge: credential values selected but no target secret store provided")
	}
	if len(src.mcp) > 0 {
		byName := map[string]string{}
		list, err := mcpNames.List(ctx)
		if err != nil {
			return nil, fmt.Errorf("mcp_servers: %w", err)
		}
		for _, s := range list {
			byName[s.Name()] = s.ID()
		}
		for _, rec := range src.mcp {
			if id, ok := byName[rec.srv.Name()]; ok && id != rec.srv.ID() {
				return nil, fmt.Errorf("mcp_servers: the name %q belongs to a different server", rec.srv.Name())
			}
		}
	}
	if len(src.memories) > 0 {
		live := map[string]string{}
		list, err := memories.ListAll(ctx)
		if err != nil {
			return nil, fmt.Errorf("memories: %w", err)
		}
		for _, m := range list {
			if m.Live() {
				live[memoryLiveKey(m)] = m.ID()
			}
		}
		for _, m := range src.memories {
			if !m.Live() {
				continue
			}
			if id, ok := live[memoryLiveKey(m)]; ok && id != m.ID() {
				return nil, fmt.Errorf("memories: a live memory named %q already exists in %s", m.Name(), m.Scope())
			}
		}
	}

	for i := range src.projects {
		if err := projects.Merge(ctx, &src.projects[i]); err != nil {
			return nil, fmt.Errorf("projects: %w", err)
		}
		counts["projects"]++
	}
	for i := range src.automations {
		if err := automations.Merge(ctx, &src.automations[i]); err != nil {
			return nil, fmt.Errorf("automations: %w", err)
		}
		counts["automations"]++
	}
	for _, rec := range src.mcp {
		var err error
		if rec.withValues {
			err = mcpServers.Merge(ctx, rec.srv)
		} else {
			err = mcpServers.MergeMetadata(ctx, rec.srv)
		}
		if err != nil {
			return nil, fmt.Errorf("mcp_servers: %w", err)
		}
		counts["mcp_servers"]++
	}
	for _, e := range src.channels {
		if err := channels.Put(ctx, e.Channel, e.Document); err != nil {
			return nil, fmt.Errorf("channel_settings: %w", err)
		}
		counts["channel_settings"]++
	}
	for _, m := range src.memories {
		if err := memories.Save(ctx, m); err != nil {
			return nil, fmt.Errorf("memories: %w", err)
		}
		counts["memories"]++
	}
	return counts, nil
}

func memoryLiveKey(m *aggregate.Memory) string {
	return m.Scope().String() + "\x00" + m.Machine().String() + "\x00" + m.Name()
}

// loadDomainSourcesFromDB reads the selected definitions through the
// owning repositories' list ports on the archive's database copy. The
// MCP read uses an empty secret accessor: the archive's credential
// values live in its own vault, merged separately, so definitions come
// back metadata-only and the target vault stays untouched.
func loadDomainSourcesFromDB(ctx context.Context, in ExtendDomainInput) (*domainSources, error) {
	out := &domainSources{}
	if in.Settings {
		projects, err := repoproject.New(in.SourceDB).List(ctx)
		if err != nil {
			return nil, fmt.Errorf("projects: %w", err)
		}
		out.projects = projects
		automations, err := repoautomation.New(in.SourceDB).List(ctx)
		if err != nil {
			return nil, fmt.Errorf("automations: %w", err)
		}
		out.automations = automations
		servers, err := repomcpserver.New(in.SourceDB, emptySecrets{}).List(ctx)
		if err != nil {
			return nil, fmt.Errorf("mcp_servers: %w", err)
		}
		for i := range servers {
			out.mcp = append(out.mcp, mcpMergeRecord{srv: &servers[i]})
		}
		docs, err := repochannel.New(in.SourceDB).Documents(ctx)
		if err != nil {
			return nil, fmt.Errorf("channel_settings: %w", err)
		}
		for _, e := range docs {
			entry, skip, err := mergeableChannelEntry(e)
			if err != nil {
				return nil, fmt.Errorf("channel_settings: %w", err)
			}
			if !skip {
				out.channels = append(out.channels, entry)
			}
		}
	}
	if in.Memory {
		memories, err := repomemory.New(in.SourceDB).ListAll(ctx)
		if err != nil {
			return nil, fmt.Errorf("memories: %w", err)
		}
		out.memories = memories
	}
	return out, nil
}

// loadDomainSourcesFromDocuments decodes the selected domain documents
// from the staged domains folder and hydrates each record through its
// aggregate's constructors — the same shapes a scoped backup wrote.
func loadDomainSourcesFromDocuments(dir string, in ExtendDomainInput) (*domainSources, error) {
	out := &domainSources{}
	if in.Settings {
		recs, err := readDomainDoc[valueobject.ExportedProject](dir, domainDocProjects, "projects")
		if err != nil {
			return nil, err
		}
		for _, e := range recs {
			p, err := exportedProject(e)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", domainDocProjects, err)
			}
			out.projects = append(out.projects, p)
		}
		recsA, err := readDomainDoc[valueobject.ExportedAutomation](dir, domainDocAutomations, "automations")
		if err != nil {
			return nil, err
		}
		for _, e := range recsA {
			a, err := exportedAutomation(e)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", domainDocAutomations, err)
			}
			out.automations = append(out.automations, a)
		}
		recsM, err := readDomainDoc[valueobject.ExportedMCPServer](dir, domainDocMCPServers, "mcp_servers")
		if err != nil {
			return nil, err
		}
		for _, e := range recsM {
			withValues := in.Credentials && (len(e.Env) > 0 || len(e.Headers) > 0)
			s, err := exportedMCPServer(e, withValues)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", domainDocMCPServers, err)
			}
			out.mcp = append(out.mcp, mcpMergeRecord{srv: s, withValues: withValues})
		}
		recsC, err := readDomainDoc[valueobject.ExportedChannelSettings](dir, domainDocChannelSettings, "channel_settings")
		if err != nil {
			return nil, err
		}
		for _, e := range recsC {
			entry, skip, err := mergeableChannelEntry(drepo.ChannelSettingsEntry{Channel: e.Channel, Document: e.Document})
			if err != nil {
				return nil, fmt.Errorf("%s: %w", domainDocChannelSettings, err)
			}
			if !skip {
				out.channels = append(out.channels, entry)
			}
		}
	}
	if in.Memory {
		recs, err := readDomainDoc[valueobject.ExportedMemory](dir, domainDocMemories, "memories")
		if err != nil {
			return nil, err
		}
		for _, e := range recs {
			m, err := exportedMemory(e)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", domainDocMemories, err)
			}
			out.memories = append(out.memories, m)
		}
	}
	return out, nil
}

// mergeableChannelEntry drops the runtime-state row and proves the
// stored document is JSON before it can be written back.
func mergeableChannelEntry(e drepo.ChannelSettingsEntry) (drepo.ChannelSettingsEntry, bool, error) {
	if e.Channel == runtimeChannelSettingsKey {
		return drepo.ChannelSettingsEntry{}, true, nil
	}
	if e.Channel == "" {
		return drepo.ChannelSettingsEntry{}, false, errors.New("a channel settings row needs its channel key")
	}
	if len(e.Document) == 0 || !json.Valid(e.Document) {
		return drepo.ChannelSettingsEntry{}, false, fmt.Errorf("channel %q settings document is not valid JSON", e.Channel)
	}
	return e, false, nil
}

// readDomainDoc decodes one staged document: a single-key envelope
// {"<key>": [ ...records... ]} exactly as the backup writer emits it.
// Missing files, wrong envelopes, and malformed records all fail — a
// restore never guesses at a document's shape, and errors name the file
// and the field, never the content.
func readDomainDoc[T any](dir, file, key string) ([]T, error) {
	raw, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil {
		return nil, fmt.Errorf("domain document %s: %w", file, err)
	}
	var env map[string]json.RawMessage
	if err := json.Unmarshal(raw, &env); err != nil || env == nil {
		return nil, fmt.Errorf("domain document %s is not a %s envelope", file, key)
	}
	body, ok := env[key]
	if !ok || len(env) != 1 {
		return nil, fmt.Errorf("domain document %s is not a %s envelope", file, key)
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	var out []T
	if err := dec.Decode(&out); err != nil {
		return nil, fmt.Errorf("domain document %s has an invalid %s list: %w", file, key, err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("domain document %s has trailing data after the %s list", file, key)
	}
	return out, nil
}

func exportedProject(e valueobject.ExportedProject) (aggregate.Project, error) {
	p, err := aggregate.NewProject(e.ID, e.Name, e.Folders, e.CreatedAt)
	if err != nil {
		return aggregate.Project{}, err
	}
	if err := p.SetInstructions(e.Instructions); err != nil {
		return aggregate.Project{}, err
	}
	p.SetPinned(e.Pinned)
	if e.MemoryGlobalEnabled != nil {
		p.SetMemoryGlobalEnabled(*e.MemoryGlobalEnabled)
	}
	if e.MemoryProjectEnabled != nil {
		p.SetMemoryProjectEnabled(*e.MemoryProjectEnabled)
	}
	if e.LocalModelsOnly != nil {
		p.SetLocalModelsOnly(*e.LocalModelsOnly)
	}
	p.Restore(e.CreatedAt, e.UpdatedAt)
	return *p, nil
}

func exportedAutomation(e valueobject.ExportedAutomation) (aggregate.Automation, error) {
	a, err := aggregate.NewAutomation(e.ID, e.Name, e.Prompt, e.CreatedAt)
	if err != nil {
		return aggregate.Automation{}, err
	}
	if err := a.SetRuntime(e.AgentID, e.ProviderID, e.ModelID, e.FusionID); err != nil {
		return aggregate.Automation{}, err
	}
	sched, err := exportedSchedule(e.Schedule)
	if err != nil {
		return aggregate.Automation{}, err
	}
	thread, ok := enum.ParseAutomationThread(e.Thread)
	if !ok {
		return aggregate.Automation{}, fmt.Errorf("unknown thread mode %q", e.Thread)
	}
	a.SetThread(thread)
	a.SetProject(e.ProjectID)
	if e.Notify != nil {
		ref, err := valueobject.NewChatRef(e.Notify.Channel, e.Notify.ChatID, e.Notify.Thread)
		if err != nil {
			return aggregate.Automation{}, err
		}
		a.SetNotify(&ref)
	}
	gate, err := valueobject.NewAutomationGate(e.Gate)
	if err != nil {
		return aggregate.Automation{}, err
	}
	var nextRunAt, expiresAt time.Time
	if e.NextRunAt != nil {
		nextRunAt = *e.NextRunAt
	}
	if e.ExpiresAt != nil {
		expiresAt = *e.ExpiresAt
	}
	a.Restore(sched, e.Enabled, nextRunAt, e.ConversationID, e.Events, e.Next, gate, e.Quiet, exportedCheck(e.Check), e.Sandboxed, expiresAt, e.CreatedAt, e.UpdatedAt, e.Version)
	return *a, nil
}

// exportedCheck rebuilds a backed-up check definition without validating
// it — the document was written by a NusaShell that already accepted it.
func exportedCheck(e *valueobject.ExportedAutomationCheck) aggregate.AutomationCheck {
	if e == nil {
		return aggregate.AutomationCheck{}
	}
	return aggregate.AutomationCheck{Kind: enum.WatchCheck(e.Kind), Target: e.Target, When: enum.WatchFire(e.When), Pattern: e.Pattern}
}

func exportedSchedule(e valueobject.ExportedSchedule) (valueobject.Schedule, error) {
	switch valueobject.ScheduleKind(e.Kind) {
	case valueobject.ScheduleOnce:
		if e.At == nil {
			return valueobject.Schedule{}, errors.New("a once schedule needs its moment")
		}
		return valueobject.NewOnceSchedule(*e.At, e.Zone)
	case valueobject.ScheduleCron:
		return valueobject.NewCronSchedule(e.Cron, e.Zone)
	case valueobject.ScheduleWebhook:
		return valueobject.NewWebhookSchedule(e.Zone)
	default:
		return valueobject.Schedule{}, fmt.Errorf("unknown schedule kind %q", e.Kind)
	}
}

func exportedMCPServer(e valueobject.ExportedMCPServer, withValues bool) (*aggregate.MCPServer, error) {
	s, err := aggregate.NewMCPServer(e.ID, e.Name, e.CreatedAt)
	if err != nil {
		return nil, err
	}
	t, ok := enum.ParseMCPTransport(e.Transport)
	if !ok {
		return nil, fmt.Errorf("unknown transport %q", e.Transport)
	}
	var env, headers map[string]string
	if withValues {
		env, headers = e.Env, e.Headers
	}
	if t.Remote() {
		err = s.SetRemote(t, e.URL, headers)
	} else {
		err = s.SetStdio(e.Command, e.Args, env)
	}
	if err != nil {
		return nil, err
	}
	s.SetEnabled(e.Enabled)
	s.Restore(e.CreatedAt, e.UpdatedAt)
	return s, nil
}

func exportedMemory(e valueobject.ExportedMemory) (*aggregate.Memory, error) {
	scope, err := valueobject.ParseMemoryScope(e.Scope)
	if err != nil {
		return nil, err
	}
	status, ok := enum.ParseMemoryStatus(e.Status)
	if !ok {
		return nil, fmt.Errorf("unknown status %q", e.Status)
	}
	// An archive from before memories named their machine was written when
	// every thread ran on the computer NusaShell is on.
	machine := valueobject.DefaultMemoryMachine(enum.MemoryType(e.Type), valueobject.LocalMemoryMachine())
	if e.Machine != "" {
		if machine, err = valueobject.ParseMemoryMachine(e.Machine); err != nil {
			return nil, err
		}
	}
	m, err := aggregate.NewMemory(e.ID, scope, machine, enum.MemoryType(e.Type), e.Name, e.Description, e.Body,
		enum.MemorySource(e.Source), e.Origin, e.CreatedAt)
	if err != nil {
		return nil, err
	}
	var verifiedAt, recalledAt, archivedAt time.Time
	if e.VerifiedAt != nil {
		verifiedAt = *e.VerifiedAt
	}
	if e.RecalledAt != nil {
		recalledAt = *e.RecalledAt
	}
	if e.ArchivedAt != nil {
		archivedAt = *e.ArchivedAt
	}
	m.SetStored(e.CreatedAt, e.UpdatedAt, verifiedAt, recalledAt, e.Recalls, status, e.Reason, archivedAt)
	return m, nil
}

// emptySecrets is the read-only SecretStore a full-source definition read
// uses: the archive's credential values live in its own vault and are
// merged separately, so every lookup answers like an absent entry and
// the write verbs refuse.
type emptySecrets struct{}

func (emptySecrets) Get(context.Context, string) (string, error) {
	return "", apperror.NewNotFoundError("secret", nil)
}

func (emptySecrets) Set(context.Context, string, string) error {
	return errors.New("emptySecrets is read-only")
}

func (emptySecrets) Delete(context.Context, string) error {
	return errors.New("emptySecrets is read-only")
}

func (emptySecrets) Close() error { return nil }
