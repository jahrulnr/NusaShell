package target

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoapprovalrule "github.com/jahrulnr/nusashell/infrastructure/repository/approvalrule"
	repoautomation "github.com/jahrulnr/nusashell/infrastructure/repository/automation"
	repochannel "github.com/jahrulnr/nusashell/infrastructure/repository/channel"
	repochatindex "github.com/jahrulnr/nusashell/infrastructure/repository/chatindex"
	repocontact "github.com/jahrulnr/nusashell/infrastructure/repository/contact"
)

func sha256Of(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func msTime(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

func (r *Repository) mappedTargetID(kind string, source domain.SourceRef) string {
	if r.run == nil {
		return ""
	}
	key, err := source.Key()
	if err != nil {
		return ""
	}
	idx, ok := r.run.index[key]
	if !ok {
		return ""
	}
	binding := r.run.idMap.Bindings[idx]
	if binding.Status != domain.BindingCommitted || binding.Target.Kind != kind {
		return ""
	}
	return binding.Target.ID
}

func issueOf(code string, source domain.SourceRef, field, message string) domain.Issue {
	src := source
	return domain.Issue{Code: code, Source: &src, Field: field, Message: message}
}

// hashBytes is defined in writer.go for object digests.

// ---- settings ----

var errSettingExcluded = errors.New("setting excluded")

func (r *Repository) importSettingsSurface(ctx context.Context, records []domain.SettingRecord) (domain.SurfaceOutcome, error) {
	outcome := domain.SurfaceOutcome{Counts: domain.Counts{Source: int64(len(records))}, Issues: []domain.Issue{}, Objects: []domain.ImportedObject{}}
	for _, record := range records {
		// Excluded and unsupported keys are classified before any ledger line:
		// an excluded key never produces a target object, so it is a skip
		// (plus its issue), never a reserve/commit pair.
		switch {
		case record.Key == "app.installed_at" || record.Key == "update.notified" || record.Key == "update.status" || record.Key == "channel.telegram.offset" || strings.HasPrefix(record.Key, "auth."):
			outcome.Counts.Skipped++
			continue
		case record.Key == "routing.defaults" || record.Key == "notify.enabled" || record.Key == "orchestration.enabled":
			outcome.Counts.Skipped++
			outcome.Issues = append(outcome.Issues, issueOf("FIELD_NOT_PORTABLE", record.Source, record.Key, "known non-portable setting"))
			continue
		case record.Key != "channel.whatsapp.settings" && record.Key != "channel.telegram.settings" && record.Key != "channel.telegram.token" && record.Key != "agent.defaults":
			outcome.Counts.Unsupported++
			outcome.Issues = append(outcome.Issues, issueOf("UNSUPPORTED_FIELD", record.Source, record.Key, "unknown setting key"))
			continue
		}
		var secretsWritten int64
		target := domain.TargetRef{Kind: "setting", ID: record.Key}
		if record.Key == "agent.defaults" {
			var doc struct {
				AgentID string `json:"agentId"`
			}
			if err := json.Unmarshal([]byte(record.Value), &doc); err == nil {
				if agentTarget := r.mappedTargetID("agent", domain.SourceRef{Kind: "agent", IDParts: []string{doc.AgentID}}); agentTarget != "" {
					target.ID = "agent.defaults/" + agentTarget
				}
			}
		}
		write := func() error {
			return r.importSetting(ctx, record, &secretsWritten, &outcome)
		}
		object, err := r.importObject(ctx, domain.SurfaceSettings, record.Source, target, write, func(ctx context.Context, id string) (string, error) {
			return r.settingDigest(ctx, record)
		})
		outcome.Secrets += secretsWritten
		if err != nil {
			if errors.Is(err, errItemFailure) {
				outcome.Counts.Failed++
				outcome.Objects = append(outcome.Objects, object)
				continue
			}
			return outcome, err
		}
		outcome.Objects = append(outcome.Objects, object)
	}
	if err := r.finishSurfaceCounts(domain.SurfaceSettings, &outcome, "setting", int64(len(records))); err != nil {
		return outcome, err
	}
	return outcome, nil
}

func (r *Repository) importSetting(ctx context.Context, record domain.SettingRecord, secretsWritten *int64, outcome *domain.SurfaceOutcome) error {
	switch record.Key {
	case "channel.whatsapp.settings", "channel.telegram.settings":
		channelName := strings.TrimSuffix(strings.TrimPrefix(record.Key, "channel."), ".settings")
		var doc map[string]json.RawMessage
		if err := json.Unmarshal([]byte(record.Value), &doc); err != nil {
			return fmt.Errorf("%w: malformed channel document", errItemFailure)
		}
		keys := channelPeopleKeys[channelName]
		if err := r.importChannelPeople(ctx, channelName, keys, doc); err != nil {
			return err
		}
		delete(doc, keys.owner)
		delete(doc, keys.people)
		delete(doc, keys.groups)
		clean, err := json.Marshal(doc)
		if err != nil {
			return err
		}
		return repochannel.New(r.db).Put(ctx, channelName, clean)
	case "channel.telegram.token":
		if err := r.secrets.Set(ctx, drepo.ChannelSecretKey("telegram", "token"), record.Value); err != nil {
			return err
		}
		*secretsWritten++
		return nil
	case "agent.defaults":
		var doc struct {
			AgentID    string                        `json:"agentId"`
			Selections []valueobject.ConfigSelection `json:"selections"`
		}
		if err := json.Unmarshal([]byte(record.Value), &doc); err != nil {
			return fmt.Errorf("%w: malformed agent defaults", errItemFailure)
		}
		targetAgent := r.mappedTargetID("agent", domain.SourceRef{Kind: "agent", IDParts: []string{doc.AgentID}})
		if targetAgent == "" {
			return fmt.Errorf("%w: agent defaults reference an unimported agent", errItemFailure)
		}
		valid := valueobject.ConfigSelections{}
		for _, sel := range doc.Selections {
			if err := sel.Valid(); err == nil {
				valid = append(valid, sel)
			} else {
				outcome.Issues = append(outcome.Issues, issueOf("UNSUPPORTED_FIELD", record.Source, "selections", "selection skipped: "+sel.ID))
			}
		}
		return r.agents.ImportDefaults(ctx, targetAgent, valid)
	}
	return errSettingExcluded
}

// channelPeopleKeys name where a source channel document kept who may
// talk: the owner's id, the allowed people ("*" for everyone), and the
// allowed groups. Contacts hold them in the target (ADR-0015).
var channelPeopleKeys = map[string]struct{ owner, people, groups string }{
	"whatsapp": {"ownerNumber", "allowedNumbers", "allowedGroups"},
	"telegram": {"ownerUserId", "allowedUserIds", "allowedGroupIds"},
}

// importChannelPeople carries a source document's owner id and allowlists
// into contacts, the way migration 0028_contacts.sql carried them forward
// for an installation that kept them: the owner id joins the owner contact,
// each allowed person becomes a trusted contact, "*" becomes the guest rule
// for strangers, and each allowed group admits its members as guests. Who
// is already a contact, and a group already kept, stay as they are. It is a
// phase of its own because a NusaMation source still has the old shape after
// the schema migration has run.
func (r *Repository) importChannelPeople(ctx context.Context, channel string, keys struct{ owner, people, groups string }, doc map[string]json.RawMessage) error {
	contacts := repocontact.New(r.db)
	now := time.Now().UTC()
	identity := func(raw string) (valueobject.ContactIdentity, bool) {
		raw = strings.TrimSpace(raw)
		if channel == "whatsapp" {
			raw = strings.Map(func(c rune) rune {
				if c >= '0' && c <= '9' {
					return c
				}
				return -1
			}, raw)
			if raw != "" {
				raw += "@s.whatsapp.net"
			}
		}
		id, err := valueobject.NewContactIdentity(channel, raw)
		return id, err == nil
	}
	held := func(id valueobject.ContactIdentity) (bool, error) {
		found, err := contacts.FindByIdentities(ctx, []valueobject.ContactIdentity{id})
		return len(found) > 0, err
	}
	var owner string
	_ = json.Unmarshal(doc[keys.owner], &owner)
	if id, ok := identity(owner); ok {
		taken, err := held(id)
		if err != nil {
			return err
		}
		if !taken {
			all, err := contacts.List(ctx)
			if err != nil {
				return err
			}
			var existing *aggregate.Contact
			for _, c := range all {
				if c.Owner() {
					existing = c
				}
			}
			if existing != nil {
				existing.AddIdentities(now, id)
				err = contacts.Save(ctx, existing, nil)
			} else {
				var c *aggregate.Contact
				if c, err = aggregate.NewContact("", "Owner", valueobject.ContactPolicyOwner, []valueobject.ContactIdentity{id}, now); err == nil {
					err = contacts.Create(ctx, c, nil)
				}
			}
			if err != nil {
				return err
			}
		}
	}
	var people []string
	_ = json.Unmarshal(doc[keys.people], &people)
	for _, raw := range people {
		if strings.TrimSpace(raw) == "*" {
			if err := contacts.SetUnknownRule(ctx, channel, enum.UnknownSenderGuest); err != nil {
				return err
			}
			continue
		}
		id, ok := identity(raw)
		if !ok {
			continue
		}
		taken, err := held(id)
		if err != nil {
			return err
		}
		if taken {
			continue
		}
		name := id.ExternalID
		if channel == "whatsapp" {
			name = "+" + strings.TrimSuffix(name, "@s.whatsapp.net")
		}
		c, err := aggregate.NewContact("", name, valueobject.ContactPolicyTrusted, []valueobject.ContactIdentity{id}, now)
		if err != nil {
			return err
		}
		if err := contacts.Create(ctx, c, nil); err != nil {
			return err
		}
	}
	var groups []string
	_ = json.Unmarshal(doc[keys.groups], &groups)
	for _, chatID := range groups {
		chatID = strings.TrimSpace(chatID)
		if chatID == "" {
			continue
		}
		if _, err := contacts.Group(ctx, channel, chatID); err == nil {
			continue
		} else if apperror.As(err).StatusCode() != apperror.StatusNotFound {
			return err
		}
		g, err := aggregate.NewContactGroup(channel, chatID, "", valueobject.ContactPolicyTrusted, enum.UnknownSenderGuest, now)
		if err != nil {
			continue
		}
		if err := contacts.SaveGroup(ctx, g, nil); err != nil {
			return err
		}
	}
	return nil
}

// settingDigestByID recomputes a setting object's digest from target state
// alone, so both import and verify can call it with the binding's target id.
func (r *Repository) settingDigestByID(ctx context.Context, id string) (string, error) {
	key := id
	if strings.HasPrefix(id, "agent.defaults/") {
		key = "agent.defaults"
	}
	switch key {
	case "channel.whatsapp.settings", "channel.telegram.settings":
		channelName := strings.TrimSuffix(strings.TrimPrefix(key, "channel."), ".settings")
		doc, err := repochannel.New(r.db).Get(ctx, channelName)
		if err != nil {
			return "", err
		}
		return sha256Of([]byte(doc)), nil
	case "channel.telegram.token":
		value, err := r.secrets.Get(ctx, drepo.ChannelSecretKey("telegram", "token"))
		if err != nil {
			return "", err
		}
		return sha256Of([]byte(value)), nil
	case "agent.defaults":
		agentTarget := strings.TrimPrefix(id, "agent.defaults/")
		agent, err := r.agents.Load(ctx, agentTarget)
		if err != nil {
			return "", err
		}
		canonical, err := json.Marshal(agent.Defaults())
		if err != nil {
			return "", err
		}
		return sha256Of(canonical), nil
	}
	return "", fmt.Errorf("unknown setting object %q", id)
}

func (r *Repository) settingDigest(ctx context.Context, record domain.SettingRecord) (string, error) {
	id := record.Key
	if record.Key == "agent.defaults" {
		var doc struct {
			AgentID string `json:"agentId"`
		}
		if err := json.Unmarshal([]byte(record.Value), &doc); err != nil {
			return "", err
		}
		id = "agent.defaults/" + r.mappedTargetID("agent", domain.SourceRef{Kind: "agent", IDParts: []string{doc.AgentID}})
	}
	return r.settingDigestByID(ctx, id)
}

// ---- automations ----

func (r *Repository) importAutomationsSurface(ctx context.Context, records []domain.AutomationRecord) (domain.SurfaceOutcome, error) {
	outcome := domain.SurfaceOutcome{Counts: domain.Counts{Source: int64(len(records))}, Issues: []domain.Issue{}, Objects: []domain.ImportedObject{}}
	now := time.Now().UTC()
	for _, record := range records {
		object, issues, blocked, err := r.importAutomation(ctx, record, now)
		outcome.Issues = append(outcome.Issues, issues...)
		if blocked {
			outcome.Counts.Blocked++
			continue
		}
		if err != nil {
			if errors.Is(err, errItemFailure) {
				outcome.Counts.Failed++
				outcome.Objects = append(outcome.Objects, object)
				continue
			}
			return outcome, err
		}
		outcome.Objects = append(outcome.Objects, object)
	}
	if err := r.finishSurfaceCounts(domain.SurfaceAutomations, &outcome, "automation", int64(len(records))); err != nil {
		return outcome, err
	}
	return outcome, nil
}

func (r *Repository) importAutomation(ctx context.Context, record domain.AutomationRecord, now time.Time) (domain.ImportedObject, []domain.Issue, bool, error) {
	var issues []domain.Issue
	canonical := strings.Join(record.Source.IDParts, "|")
	targetID := domain.DeterministicID(domain.TargetPrefix("automation"), []byte("automations|"+canonical))
	target := domain.TargetRef{Kind: "automation", ID: targetID}

	// Blocking validation happens before any ledger line is reserved.
	if len(record.Prompt) > aggregate.MaxAutomationPrompt {
		return domain.ImportedObject{}, append(issues, issueOf("PROMPT_TOO_LARGE", record.Source, "prompt", "prompt exceeds the target bound")), true, nil
	}
	agentTarget := r.mappedTargetID("agent", record.Agent)
	if agentTarget == "" {
		return domain.ImportedObject{}, append(issues, issueOf("DEPENDENCY_MISSING", record.Source, "agent", "agent does not resolve to an imported agent")), true, nil
	}
	var sched valueobject.Schedule
	var err error
	switch record.Schedule {
	case "once":
		sched, err = valueobject.NewOnceSchedule(msTime(record.RunAtMs), record.Timezone)
	case "cron":
		sched, err = valueobject.NewCronSchedule(record.Cron, record.Timezone)
	default:
		err = fmt.Errorf("unknown schedule")
	}
	if err != nil {
		return domain.ImportedObject{}, append(issues, issueOf("UNSUPPORTED_FIELD", record.Source, "schedule", "unparseable or unknown schedule")), true, nil
	}
	thread := enum.AutomationThreadNew
	switch record.SessionMode {
	case "same":
		thread = enum.AutomationThreadSame
	case "isolated":
	default:
		issues = append(issues, issueOf("FIELD_NOT_PORTABLE", record.Source, "session_mode", "unknown session mode mapped to new"))
	}
	convTarget := ""
	if record.Conversation != nil {
		convTarget = r.mappedTargetID("conversation", *record.Conversation)
		if convTarget == "" {
			return domain.ImportedObject{}, append(issues, issueOf("DEPENDENCY_MISSING", record.Source, "conversation", "conversation does not resolve")), true, nil
		}
	}

	write := func() error {
		a, err := aggregate.NewAutomation(targetID, record.Name, record.Prompt, msTime(record.CreatedAtMs))
		if err != nil {
			return fmt.Errorf("%w: %v", errItemFailure, err)
		}
		if err := a.SetRuntime(agentTarget, "", "", ""); err != nil {
			return fmt.Errorf("%w: %v", errItemFailure, err)
		}
		if err := a.SetSchedule(sched, now); err != nil {
			return fmt.Errorf("%w: %v", errItemFailure, err)
		}
		nextRun := a.NextRunAt()
		enabled := record.Enabled
		if record.Schedule == "once" && !msTime(record.RunAtMs).IsZero() && msTime(record.RunAtMs).Before(now) {
			enabled = false
			nextRun = time.Time{}
			issues = append(issues, issueOf("SCHEDULE_IN_PAST", record.Source, "run_at", "past one-time schedule imported disabled"))
		}
		a.SetThread(thread)
		if record.NotifyChannel != "" || record.NotifyTarget != "" {
			if chat, err := valueobject.NewChatRef(record.NotifyChannel, record.NotifyTarget, ""); err == nil {
				a.SetNotify(&chat)
			} else {
				issues = append(issues, issueOf("FIELD_NOT_PORTABLE", record.Source, "notify", "notify pair invalid; imported without notify"))
			}
		}
		a.Restore(sched, enabled, nextRun, convTarget, nil, "", valueobject.AutomationGate{}, false, aggregate.AutomationCheck{}, false, msTime(record.ExpiresAtMs), msTime(record.CreatedAtMs), msTime(record.UpdatedAtMs), 0)
		return repoautomation.New(r.db).Import(ctx, a)
	}
	object, err := r.importObject(ctx, domain.SurfaceAutomations, record.Source, target, write, func(ctx context.Context, id string) (string, error) {
		return repoautomation.New(r.db).ImportDigest(ctx, id)
	})
	return object, issues, false, err
}

// ---- automation runs ----

func (r *Repository) importAutomationRunsSurface(ctx context.Context, records []domain.AutomationRunRecord) (domain.SurfaceOutcome, error) {
	outcome := domain.SurfaceOutcome{Counts: domain.Counts{Source: int64(len(records))}, Issues: []domain.Issue{}, Objects: []domain.ImportedObject{}}
	for _, record := range records {
		automationTarget := r.mappedTargetID("automation", record.Automation)
		if automationTarget == "" {
			outcome.Issues = append(outcome.Issues, issueOf("DEPENDENCY_MISSING", record.Source, "automation", "automation does not resolve"))
			outcome.Counts.Blocked++
			continue
		}
		canonical := strings.Join(record.Source.IDParts, "|")
		targetID := domain.DeterministicID(domain.TargetPrefix("automation-run"), []byte("automation_runs|"+canonical))
		target := domain.TargetRef{Kind: "automation-run", ID: targetID}
		write := func() error {
			status, ok := enum.ParseRunStatus(record.Status)
			if !ok {
				status = enum.RunFailed
			}
			note := record.Error
			switch record.Status {
			case "queued", "running", "waiting_approval":
				status = enum.RunInterrupted
				note = "interrupted by migration"
			}
			convTarget := ""
			if record.Conversation != nil {
				convTarget = r.mappedTargetID("conversation", *record.Conversation)
			}
			run := entity.RestoreAutomationRun(targetID, automationTarget, msTime(record.ScheduledAtMs), msTime(record.StartedAtMs),
				msTime(record.EndedAtMs), convTarget, "", status, note, false, false, "", "", "")
			return repoautomation.New(r.db).ImportRun(ctx, run)
		}
		object, err := r.importObject(ctx, domain.SurfaceAutomationRuns, record.Source, target, write, func(ctx context.Context, id string) (string, error) {
			return repoautomation.New(r.db).RunDigest(ctx, id)
		})
		if err != nil {
			if errors.Is(err, errItemFailure) {
				outcome.Counts.Failed++
				outcome.Objects = append(outcome.Objects, object)
				continue
			}
			return outcome, err
		}
		outcome.Objects = append(outcome.Objects, object)
	}
	if err := r.finishSurfaceCounts(domain.SurfaceAutomationRuns, &outcome, "automation-run", int64(len(records))); err != nil {
		return outcome, err
	}
	return outcome, nil
}

// ---- approval rules ----

func (r *Repository) importApprovalRulesSurface(ctx context.Context, records []domain.ApprovalRuleRecord) (domain.SurfaceOutcome, error) {
	outcome := domain.SurfaceOutcome{Counts: domain.Counts{Source: int64(len(records))}, Issues: []domain.Issue{}, Objects: []domain.ImportedObject{}}
	deny := func(record domain.ApprovalRuleRecord, field string) {
		outcome.Counts.Unsupported++
		outcome.Issues = append(outcome.Issues, issueOf("NON_EQUIVALENT_APPROVAL", record.Source, field, "approval rule has no exact target equivalent"))
	}
	type seenKey struct{ conv, action string }
	seen := map[seenKey]bool{}
	for _, record := range records {
		if record.Scope != "conversation" || record.Conversation == nil || record.Action != "allow" || record.ToolName != "" {
			deny(record, "scope/action/tool_name")
			continue
		}
		action := enum.ParseToolAction(record.ToolKind)
		if action == enum.ToolActionOther {
			deny(record, "tool_kind")
			continue
		}
		convTarget := r.mappedTargetID("conversation", *record.Conversation)
		if convTarget == "" {
			deny(record, "conversation")
			continue
		}
		agentTarget := ""
		if record.Agent != nil {
			agentTarget = r.mappedTargetID("agent", *record.Agent)
			if agentTarget == "" {
				deny(record, "agent")
				continue
			}
		}
		key := seenKey{convTarget, string(action)}
		if seen[key] {
			outcome.Counts.Skipped++
			outcome.Issues = append(outcome.Issues, issueOf("NON_EQUIVALENT_APPROVAL", record.Source, "duplicate", "older duplicate collapsed"))
			continue
		}
		seen[key] = true
		canonical := strings.Join(record.Source.IDParts, "|")
		targetID := domain.DeterministicID(domain.TargetPrefix("approval-rule"), []byte("approval_rules|"+canonical))
		target := domain.TargetRef{Kind: "approval-rule", ID: targetID}
		write := func() error {
			rule, err := aggregate.NewApprovalRule(targetID, convTarget, agentTarget, action, msTime(record.CreatedAtMs))
			if err != nil {
				return fmt.Errorf("%w: %v", errItemFailure, err)
			}
			return repoapprovalrule.New(r.db).Import(ctx, rule)
		}
		object, err := r.importObject(ctx, domain.SurfaceApprovalRules, record.Source, target, write, func(ctx context.Context, id string) (string, error) {
			return repoapprovalrule.New(r.db).ImportDigest(ctx, id)
		})
		if err != nil {
			if errors.Is(err, errItemFailure) {
				outcome.Counts.Failed++
				outcome.Objects = append(outcome.Objects, object)
				continue
			}
			return outcome, err
		}
		outcome.Objects = append(outcome.Objects, object)
	}
	if err := r.finishSurfaceCounts(domain.SurfaceApprovalRules, &outcome, "approval-rule", int64(len(records))); err != nil {
		return outcome, err
	}
	return outcome, nil
}

// ---- channel links ----

func (r *Repository) importChannelLinksSurface(ctx context.Context, records []domain.ChannelLinkRecord) (domain.SurfaceOutcome, error) {
	outcome := domain.SurfaceOutcome{Counts: domain.Counts{Source: int64(len(records))}, Issues: []domain.Issue{}, Objects: []domain.ImportedObject{}}
	for _, record := range records {
		convTarget := r.mappedTargetID("conversation", record.Conversation)
		knownChannel := record.Channel == "whatsapp" || record.Channel == "telegram"
		if convTarget == "" || !knownChannel {
			outcome.Counts.Blocked++
			outcome.Issues = append(outcome.Issues, issueOf("DEPENDENCY_MISSING", record.Source, "conversation/channel", "channel or conversation does not resolve"))
			continue
		}
		target := domain.TargetRef{Kind: "channel-link", ID: record.Channel + "/" + record.ExternalID + "/" + record.ThreadID}
		write := func() error {
			chat, err := valueobject.NewChatRef(record.Channel, record.ExternalID, record.ThreadID)
			if err != nil {
				return fmt.Errorf("%w: %v", errItemFailure, err)
			}
			link, err := aggregate.NewChannelLink(chat, convTarget, record.DisplayName, record.IsGroup, msTime(record.CreatedAtMs))
			if err != nil {
				return fmt.Errorf("%w: %v", errItemFailure, err)
			}
			return repochannel.New(r.db).Save(ctx, link)
		}
		object, err := r.importObject(ctx, domain.SurfaceChannelLinks, record.Source, target, write, func(ctx context.Context, id string) (string, error) {
			return r.channelLinkDigest(ctx, record)
		})
		if err != nil {
			if errors.Is(err, errItemFailure) {
				outcome.Counts.Failed++
				outcome.Objects = append(outcome.Objects, object)
				continue
			}
			return outcome, err
		}
		outcome.Objects = append(outcome.Objects, object)
	}
	if err := r.finishSurfaceCounts(domain.SurfaceChannelLinks, &outcome, "channel-link", int64(len(records))); err != nil {
		return outcome, err
	}
	return outcome, nil
}

func (r *Repository) channelLinkDigestByID(ctx context.Context, id string) (string, error) {
	parts := strings.Split(id, "/")
	if len(parts) < 3 {
		return "", fmt.Errorf("bad channel link id %q", id)
	}
	thread := parts[len(parts)-1]
	external := strings.Join(parts[1:len(parts)-1], "/")
	var conv, display string
	var group bool
	var created int64
	err := r.db.QueryRowContext(ctx, `SELECT conversation_id, display_name, is_group, created_at FROM channel_links
		WHERE channel = ? AND chat_id = ? AND thread_id = ?`, parts[0], external, thread).
		Scan(&conv, &display, &group, &created)
	if err != nil {
		return "", err
	}
	return sha256Of([]byte(strings.Join([]string{parts[0], external, thread, conv, display, fmt.Sprint(group), fmt.Sprint(created)}, "\x00"))), nil
}

func (r *Repository) channelLinkDigest(ctx context.Context, record domain.ChannelLinkRecord) (string, error) {
	var conv, display string
	var group bool
	var created int64
	err := r.db.QueryRowContext(ctx, `SELECT conversation_id, display_name, is_group, created_at FROM channel_links
		WHERE channel = ? AND chat_id = ? AND thread_id = ?`, record.Channel, record.ExternalID, record.ThreadID).
		Scan(&conv, &display, &group, &created)
	if err != nil {
		return "", err
	}
	return sha256Of([]byte(strings.Join([]string{record.Channel, record.ExternalID, record.ThreadID, conv, display, fmt.Sprint(group), fmt.Sprint(created)}, "\x00"))), nil
}

// ---- channel history ----

func (r *Repository) importChannelHistorySurface(ctx context.Context, records []domain.ChannelHistoryRecord) (domain.SurfaceOutcome, error) {
	outcome := domain.SurfaceOutcome{Counts: domain.Counts{Source: int64(len(records))}, Issues: []domain.Issue{}, Objects: []domain.ImportedObject{}}
	for _, record := range records {
		canonical := strings.Join(record.Source.IDParts, "|")
		target := domain.TargetRef{Kind: "channel-message", ID: record.Channel + "/" + canonical}
		write := func() error {
			parts := strings.Split(canonical, "/")
			if len(parts) != 2 {
				return fmt.Errorf("%w: bad canonical ref", errItemFailure)
			}
			receipt, _ := valueobject.ParseReceipt(record.Receipt)
			return repochatindex.New(r.db).Save(ctx, drepo.ChatMessage{
				Channel: record.Channel, Chat: record.ChatID, ID: parts[1],
				Sender: record.Sender, SenderName: record.SenderName, ChatName: record.ChatName,
				At: msTime(record.AtMs), FromMe: record.FromMe, Group: record.Group,
				Text: record.Text, Raw: record.Raw, Live: record.Live, Explicit: false, Receipt: receipt,
			})
		}
		object, err := r.importObject(ctx, domain.SurfaceChannelHistory, record.Source, target, write, func(ctx context.Context, id string) (string, error) {
			return r.chatMessageDigest(ctx, record)
		})
		if err != nil {
			if errors.Is(err, errItemFailure) {
				outcome.Counts.Failed++
				outcome.Objects = append(outcome.Objects, object)
				continue
			}
			return outcome, err
		}
		outcome.Objects = append(outcome.Objects, object)
	}
	if err := r.finishSurfaceCounts(domain.SurfaceChannelHistory, &outcome, "channel-message", int64(len(records))); err != nil {
		return outcome, err
	}
	return outcome, nil
}

func (r *Repository) chatMessageDigestByID(ctx context.Context, id string) (string, error) {
	// id is channel/chatJID/messageID; the chat JID itself contains no slash
	// in practice but may, so split off the channel prefix and message suffix.
	rest := strings.TrimPrefix(id, "whatsapp/")
	idx := strings.LastIndex(rest, "/")
	if idx <= 0 {
		return "", fmt.Errorf("bad chat message id %q", id)
	}
	return r.chatMessageDigestParts(ctx, "whatsapp", rest[:idx], rest[idx+1:])
}

func (r *Repository) chatMessageDigestParts(ctx context.Context, channel, chat, message string) (string, error) {
	var text, raw string
	var atMs int64
	var fromMe, group bool
	err := r.db.QueryRowContext(ctx, `SELECT text, raw, at_ms, from_me, is_group FROM chat_messages WHERE channel = ? AND chat_id = ? AND message_id = ?`,
		channel, chat, message).Scan(&text, &raw, &atMs, &fromMe, &group)
	if err != nil {
		return "", err
	}
	return sha256Of([]byte(strings.Join([]string{channel, chat, message, text, raw, fmt.Sprint(atMs), fmt.Sprint(fromMe), fmt.Sprint(group)}, "\x00"))), nil
}

func (r *Repository) chatMessageDigest(ctx context.Context, record domain.ChannelHistoryRecord) (string, error) {
	canonical := strings.Join(record.Source.IDParts, "|")
	parts := strings.Split(canonical, "/")
	if len(parts) != 2 {
		return "", fmt.Errorf("bad canonical ref")
	}
	return r.chatMessageDigestParts(ctx, record.Channel, parts[0], parts[1])
}
