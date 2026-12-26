package repobackup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// DomainSources are the repository ports a partial backup reads the
// DB-backed categories through. Whole backups never touch them — the
// nusashell.db snapshot carries every domain. A nil port errors the
// Units call that would need its document, never silently empties it.
type DomainSources struct {
	Projects        drepo.Project
	Automations     drepo.Automation
	MCPServers      drepo.MCPServer
	ChannelSettings drepo.ChannelSettings
	Memories        drepo.Memories
}

// Domain document entry names — zip root, not under storage/.
const (
	docProjects        = "domains/projects.json"
	docAutomations     = "domains/automations.json"
	docMCPServers      = "domains/mcp_servers.json"
	docChannelSettings = "domains/channel_settings.json"
	docMemories        = "domains/memories.json"
)

// domainSpec is one exportable document: its unit id, progress label,
// and whether its port is wired.
type domainSpec struct {
	id    string
	label string
	ok    bool
}

// domainUnits lists the documents a partial selection needs: settings
// exports its four DB-backed domains, memory its one. withSecrets decides
// whether the MCP document carries env/header values or key names only.
func (s *Source) domainUnits(sel drepo.BackupSelection, cat valueobject.BackupCategory) ([]drepo.BackupUnit, error) {
	if s.domains == nil {
		return nil, errors.New("backup source: domain export is not configured")
	}
	withSecrets := slices.Contains(sel.Categories, valueobject.BackupCredentials)
	var specs []domainSpec
	switch cat {
	case valueobject.BackupSettings:
		specs = []domainSpec{
			{"domain:projects", "projects", s.domains.Projects != nil},
			{"domain:automations", "automations", s.domains.Automations != nil},
			{"domain:mcp_servers", "MCP servers", s.domains.MCPServers != nil},
			{"domain:channel_settings", "channel settings", s.domains.ChannelSettings != nil},
		}
		if withSecrets {
			specs[2].id = "domain:mcp_servers:secrets"
		}
	case valueobject.BackupMemory:
		specs = []domainSpec{{"domain:memories", "memories", s.domains.Memories != nil}}
	}
	var us []drepo.BackupUnit
	for _, sp := range specs {
		if !sp.ok {
			return nil, fmt.Errorf("backup source: %s export is not configured", sp.label)
		}
		us = append(us, drepo.BackupUnit{ID: sp.id, Label: sp.label, Category: cat})
	}
	return us, nil
}

// snapshotDomain builds one domain document in memory and adds it as a
// single zip entry. A repository error fails the unit — a partial
// archive without its document is never produced.
func (s *Source) snapshotDomain(ctx context.Context, u drepo.BackupUnit, add func(valueobject.BackupCategory, string, io.Reader) error) error {
	var entry string
	var doc any
	var err error
	switch u.ID {
	case "domain:projects":
		entry, doc, err = exportProjects(ctx, s.domains.Projects)
	case "domain:automations":
		entry, doc, err = exportAutomations(ctx, s.domains.Automations)
	case "domain:mcp_servers":
		entry, doc, err = exportMCPServers(ctx, s.domains.MCPServers, false)
	case "domain:mcp_servers:secrets":
		entry, doc, err = exportMCPServers(ctx, s.domains.MCPServers, true)
	case "domain:channel_settings":
		entry, doc, err = exportChannelSettings(ctx, s.domains.ChannelSettings)
	case "domain:memories":
		entry, doc, err = exportMemories(ctx, s.domains.Memories)
	default:
		return fmt.Errorf("backup source: malformed unit %q", u.ID)
	}
	if err != nil {
		return err
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	return add(u.Category, entry, bytes.NewReader(raw))
}

// The document envelopes: {"<domain>": [ ...records... ]}.
type projectsDocument struct {
	Projects []valueobject.ExportedProject `json:"projects"`
}

type automationsDocument struct {
	Automations []valueobject.ExportedAutomation `json:"automations"`
}

type mcpServersDocument struct {
	MCPServers []valueobject.ExportedMCPServer `json:"mcp_servers"`
}

type channelSettingsDocument struct {
	ChannelSettings []valueobject.ExportedChannelSettings `json:"channel_settings"`
}

type memoriesDocument struct {
	Memories []valueobject.ExportedMemory `json:"memories"`
}

func exportProjects(ctx context.Context, repo drepo.Project) (string, any, error) {
	list, err := repo.List(ctx)
	if err != nil {
		return "", nil, err
	}
	records := make([]valueobject.ExportedProject, 0, len(list))
	for _, p := range list {
		memoryGlobal, memoryProject, localOnly := p.MemoryGlobalEnabled(), p.MemoryProjectEnabled(), p.LocalModelsOnly()
		records = append(records, valueobject.ExportedProject{
			ID: p.ID(), Name: p.Name(), Folders: p.Folders(), Instructions: p.Instructions(),
			Pinned: p.Pinned(), MemoryGlobalEnabled: &memoryGlobal, MemoryProjectEnabled: &memoryProject,
			LocalModelsOnly: &localOnly,
			CreatedAt:       p.CreatedAt().UTC(), UpdatedAt: p.UpdatedAt().UTC(),
		})
	}
	return docProjects, projectsDocument{Projects: records}, nil
}

func exportAutomations(ctx context.Context, repo drepo.Automation) (string, any, error) {
	list, err := repo.List(ctx)
	if err != nil {
		return "", nil, err
	}
	records := make([]valueobject.ExportedAutomation, 0, len(list))
	for _, a := range list {
		s := a.Schedule()
		es := valueobject.ExportedSchedule{Kind: string(s.Kind()), Cron: s.Cron(), Zone: s.Zone()}
		if s.Kind() == valueobject.ScheduleOnce {
			at := s.At().UTC()
			es.At = &at
		}
		rec := valueobject.ExportedAutomation{
			ID: a.ID(), Name: a.Name(), Prompt: a.Prompt(),
			AgentID: a.AgentID(), ProviderID: a.ProviderID(), ModelID: a.ModelID(), FusionID: a.FusionID(),
			Schedule: es, Events: a.Events(), Thread: string(a.Thread()),
			ConversationID: a.ConversationID(), ProjectID: a.ProjectID(), Next: a.Next(),
			Gate: string(a.Gate().When()), Quiet: a.Quiet(), Sandboxed: a.Sandboxed(), Enabled: a.Enabled(),
			CreatedAt: a.CreatedAt().UTC(), UpdatedAt: a.UpdatedAt().UTC(), Version: a.Version(),
		}
		if n := a.Notify(); n != nil {
			rec.Notify = &valueobject.ExportedChatRef{Channel: n.Channel(), ChatID: n.ChatID(), Thread: n.Thread()}
		}
		if c := a.Check(); !c.IsZero() {
			rec.Check = &valueobject.ExportedAutomationCheck{Kind: string(c.Kind), Target: c.Target, When: string(c.When), Pattern: c.Pattern}
		}
		if !a.ExpiresAt().IsZero() {
			t := a.ExpiresAt().UTC()
			rec.ExpiresAt = &t
		}
		if !a.NextRunAt().IsZero() {
			t := a.NextRunAt().UTC()
			rec.NextRunAt = &t
		}
		records = append(records, rec)
	}
	return docAutomations, automationsDocument{Automations: records}, nil
}

// exportMCPServers writes env/header values only withSecrets; otherwise
// the record carries the key names alone.
func exportMCPServers(ctx context.Context, repo drepo.MCPServer, withSecrets bool) (string, any, error) {
	list, err := repo.List(ctx)
	if err != nil {
		return "", nil, err
	}
	records := make([]valueobject.ExportedMCPServer, 0, len(list))
	for _, s := range list {
		rec := valueobject.ExportedMCPServer{
			ID: s.ID(), Name: s.Name(), Transport: s.Transport().String(),
			Command: s.Command(), Args: s.Args(), URL: s.URL(), Enabled: s.Enabled(),
			CreatedAt: s.CreatedAt().UTC(), UpdatedAt: s.UpdatedAt().UTC(),
		}
		if withSecrets {
			rec.Env = s.Env()
			rec.Headers = s.Headers()
		} else {
			rec.EnvKeys = sortedKeys(s.Env())
			rec.HeaderKeys = sortedKeys(s.Headers())
		}
		records = append(records, rec)
	}
	return docMCPServers, mcpServersDocument{MCPServers: records}, nil
}

func sortedKeys(m map[string]string) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func exportChannelSettings(ctx context.Context, repo drepo.ChannelSettings) (string, any, error) {
	list, err := repo.Documents(ctx)
	if err != nil {
		return "", nil, err
	}
	records := make([]valueobject.ExportedChannelSettings, 0, len(list))
	for _, e := range list {
		records = append(records, valueobject.ExportedChannelSettings{Channel: e.Channel, Document: e.Document})
	}
	return docChannelSettings, channelSettingsDocument{ChannelSettings: records}, nil
}

func exportMemories(ctx context.Context, repo drepo.Memories) (string, any, error) {
	list, err := repo.ListAll(ctx)
	if err != nil {
		return "", nil, err
	}
	records := make([]valueobject.ExportedMemory, 0, len(list))
	for _, m := range list {
		rec := valueobject.ExportedMemory{
			ID: m.ID(), Scope: m.Scope().String(), Machine: m.Machine().String(), Type: string(m.Type()), Name: m.Name(),
			Description: m.Description(), Body: m.Body(), Source: string(m.Source()), Origin: m.Origin(),
			Status: string(m.Status()), Reason: m.Reason(), Recalls: m.Recalls(),
			CreatedAt: m.CreatedAt().UTC(), UpdatedAt: m.UpdatedAt().UTC(),
		}
		if !m.VerifiedAt().IsZero() {
			t := m.VerifiedAt().UTC()
			rec.VerifiedAt = &t
		}
		if !m.RecalledAt().IsZero() {
			t := m.RecalledAt().UTC()
			rec.RecalledAt = &t
		}
		if !m.ArchivedAt().IsZero() {
			t := m.ArchivedAt().UTC()
			rec.ArchivedAt = &t
		}
		records = append(records, rec)
	}
	return docMemories, memoriesDocument{Memories: records}, nil
}
