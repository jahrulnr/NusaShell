package target

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// importWorkspaceSurface streams every workspace file from the source tree
// into the migration's workspace child, hashing while copying. An existing
// file with identical bytes is a skip; different bytes under the same path
// are a conflict. File content never passes through the control plane.
func (r *Repository) importWorkspaceSurface(ctx context.Context, records []domain.WorkspaceRecord) (domain.SurfaceOutcome, error) {
	outcome := domain.SurfaceOutcome{Counts: domain.Counts{Source: int64(len(records))}, Issues: []domain.Issue{}, Objects: []domain.ImportedObject{}}
	for _, record := range records {
		object, err := r.importWorkspaceFile(ctx, record)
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
	if err := r.finishSurfaceCounts(domain.SurfaceWorkspace, &outcome, "workspace", int64(len(records))); err != nil {
		return outcome, err
	}
	return outcome, nil
}

func (r *Repository) importWorkspaceFile(ctx context.Context, record domain.WorkspaceRecord) (domain.ImportedObject, error) {
	targetID, err := surfaceTargetID(domain.SurfaceWorkspace, "workspace", record.Source)
	if err != nil {
		return domain.ImportedObject{}, err
	}
	target := domain.TargetRef{Kind: "workspace", ID: targetID}
	relative := filepath.Clean(record.RelativePath)
	if relative == "." || strings.HasPrefix(relative, "..") || filepath.IsAbs(relative) {
		return domain.ImportedObject{}, errItemFailure
	}
	targetPath := filepath.Join(r.run.input.Target.WorkspaceChild, relative)
	sourcePath := filepath.Join(r.run.input.Source.Root, "workspace", relative)
	write := func() error {
		return copyWorkspaceFile(sourcePath, targetPath, record.SHA256, record.Size)
	}
	return r.importObject(ctx, domain.SurfaceWorkspace, record.Source, target, write, func(context.Context, string) (string, error) {
		return hashTargetFile(targetPath)
	})
}

// copyWorkspaceFile streams source to target atomically (temp file, fsync,
// rename, dir fsync), verifying size and digest against the inventory's
// record. A mismatch means the source changed after fingerprinting.
func copyWorkspaceFile(sourcePath, targetPath, wantDigest string, wantSize int64) error {
	source, err := os.Open(sourcePath)
	if err != nil {
		return errItemFailure
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return errItemFailure
	}
	existing, err := os.ReadFile(targetPath)
	if err == nil {
		sum := sha256.Sum256(existing)
		if hex.EncodeToString(sum[:]) == wantDigest && int64(len(existing)) == wantSize {
			return nil
		}
		return fmt.Errorf("workspace file content differs from the imported object: %s", targetPath)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(targetPath), ".migrate-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	h := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(tmp, h), source)
	if copyErr == nil {
		if err := tmp.Sync(); err != nil {
			copyErr = err
		}
	}
	if err := tmp.Close(); err != nil && copyErr == nil {
		copyErr = err
	}
	if copyErr != nil {
		return copyErr
	}
	if written != wantSize || hex.EncodeToString(h.Sum(nil)) != wantDigest {
		return fmt.Errorf("%w: workspace file changed after fingerprinting", errItemFailure)
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmpName, targetPath); err != nil {
		return err
	}
	if d, err := os.Open(filepath.Dir(targetPath)); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

func hashTargetFile(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// importUploadsSurface copies upload blobs into the target store under
// deterministic ids, hashing the source read so a mid-run change fails the
// object rather than importing corrupted bytes.
func (r *Repository) importUploadsSurface(ctx context.Context, records []domain.UploadRecord) (domain.SurfaceOutcome, error) {
	outcome := domain.SurfaceOutcome{Counts: domain.Counts{Source: int64(len(records))}, Issues: []domain.Issue{}, Objects: []domain.ImportedObject{}}
	for _, record := range records {
		if record.Message == nil {
			// A room-level upload imports into the store but attaches to no
			// message — the field it could not map is named, one per upload.
			outcome.Issues = append(outcome.Issues, domain.Issue{Code: "FIELD_NOT_PORTABLE", Source: &record.Source, Field: "message",
				Message: "room-level upload imports unattached to any message", Retryable: false})
		}
		object, err := r.importUpload(ctx, record)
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
	if err := r.finishSurfaceCounts(domain.SurfaceUploads, &outcome, "upload", int64(len(records))); err != nil {
		return outcome, err
	}
	return outcome, nil
}

func (r *Repository) importUpload(ctx context.Context, record domain.UploadRecord) (domain.ImportedObject, error) {
	targetID, err := surfaceTargetID(domain.SurfaceUploads, "upload", record.Source)
	if err != nil {
		return domain.ImportedObject{}, err
	}
	target := domain.TargetRef{Kind: "upload", ID: targetID}
	write := func() error {
		sourcePath := filepath.Join(r.run.input.Source.Root, filepath.Clean(record.RelativePath))
		data, err := os.ReadFile(sourcePath)
		if err != nil {
			return errItemFailure
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != record.SHA256 {
			return fmt.Errorf("%w: upload bytes changed after fingerprinting", errItemFailure)
		}
		return r.uploads.Import(ctx, targetID, record.Name, record.MediaType, record.SHA256, data)
	}
	return r.importObject(ctx, domain.SurfaceUploads, record.Source, target, write, r.uploads.ImportDigest)
}

// importConversationsSurface writes each room with its full message tail as
// one atomic object. Labels are reconciled against every room imported in
// this run: first occurrence keeps its label, duplicates gain a deterministic
// suffix, empty labels are minted from the target id. Message and label
// counts are derived surfaces reported through the outcome.
func (r *Repository) importConversationsSurface(ctx context.Context, records []domain.ConversationRecord) (domain.SurfaceOutcome, error) {
	outcome := domain.SurfaceOutcome{Counts: domain.Counts{Source: int64(len(records))}, Issues: []domain.Issue{}, Objects: []domain.ImportedObject{}}
	labelsUsed := map[string]string{}
	messagesCounts := domain.Counts{}
	labelsCounts := domain.Counts{}
	for _, record := range records {
		object, derived, issues, err := r.importConversation(ctx, record, labelsUsed)
		outcome.Issues = append(outcome.Issues, issues...)
		messagesCounts.Source += derived.messagesSource
		messagesCounts.Imported += derived.messagesImported
		messagesCounts.Blocked += derived.messagesBlocked
		labelsCounts.Source += derived.labelsSource
		labelsCounts.Imported += derived.labelsImported
		labelsCounts.Unsupported += derived.labelsUnsupported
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
	outcome.Derived = map[domain.SurfaceID]domain.Counts{
		domain.SurfaceMessages: messagesCounts,
		domain.SurfaceLabels:   labelsCounts,
	}
	if err := r.finishSurfaceCounts(domain.SurfaceConversations, &outcome, "conversation", int64(len(records))); err != nil {
		return outcome, err
	}
	return outcome, nil
}

type conversationDerived struct {
	messagesSource, messagesImported, messagesBlocked int64
	labelsSource, labelsImported, labelsUnsupported   int64
}

func (r *Repository) importConversation(ctx context.Context, record domain.ConversationRecord, labelsUsed map[string]string) (domain.ImportedObject, conversationDerived, []domain.Issue, error) {
	derived := conversationDerived{messagesSource: int64(len(record.Messages)), labelsSource: 1}
	issues := []domain.Issue{}
	// The owning agent must have been imported in this or a prior run; the
	// ID map is the only honest resolution because ids are deterministic.
	agentTarget := r.run.committedByFirstPart["agent|"+record.Agent]
	if agentTarget == "" && record.Agent != "" {
		issues = append(issues, domain.Issue{Code: "DEPENDENCY_MISSING", Source: &record.Source, Field: "agent_id",
			Message: "the owning agent was not imported", Retryable: false})
		derived.messagesBlocked += int64(len(record.Messages))
		return domain.ImportedObject{Source: record.Source, State: domain.LedgerFailed}, derived, issues, errItemFailure
	}
	targetID, err := surfaceTargetID(domain.SurfaceConversations, "conversation", record.Source)
	if err != nil {
		return domain.ImportedObject{}, derived, issues, err
	}
	target := domain.TargetRef{Kind: "conversation", ID: targetID}
	if record.Archived {
		// The target has no archived state; the room imports as a normal
		// one and the loss is reported, never silent.
		issues = append(issues, domain.Issue{Code: "FIELD_NOT_PORTABLE", Source: &record.Source, Field: "archived",
			Message: "archived state has no target equivalent; the room imports unarchived", Retryable: false})
	}

	// Labels are unique across the target. An empty source label is minted
	// from the target id; a label already held by another room gains a
	// deterministic numeric suffix. Every room ends with exactly one label, so
	// every room counts as imported on the labels surface. A renamed label
	// changed the handle the source used, so it also counts as unsupported.
	label := strings.TrimSpace(record.Label)
	if label == "" {
		short := targetID
		if len(short) > 6 {
			short = short[len(short)-6:]
		}
		label = "room-" + short
		issues = append(issues, domain.Issue{Code: "FIELD_NOT_PORTABLE", Source: &record.Source, Field: "label",
			Message: "empty source label was replaced by a deterministic minted label", Retryable: false})
	}
	if owner, taken := labelsUsed[label]; taken && owner != record.Source.IDParts[0] {
		base := label
		for i := 2; ; i++ {
			candidate := fmt.Sprintf("%s-%d", base, i)
			if _, clash := labelsUsed[candidate]; !clash {
				label = candidate
				break
			}
		}
		issues = append(issues, domain.Issue{Code: "LABEL_RENAMED", Source: &record.Source, Field: "label",
			Message: "label already held by another room was renamed deterministically", Retryable: false})
		derived.labelsUnsupported++
	}
	derived.labelsImported++
	labelsUsed[label] = record.Source.IDParts[0]

	// cwd inside the source workspace tree moves under the workspace child;
	// an external absolute path is preserved with a warning.
	workspace := ""
	if record.Cwd != "" {
		sourceWorkspace := filepath.Join(r.run.input.Source.Root, "workspace")
		clean := filepath.Clean(record.Cwd)
		if rel, err := filepath.Rel(sourceWorkspace, clean); err == nil && !strings.HasPrefix(rel, "..") {
			workspace = filepath.Join(r.run.input.Target.WorkspaceChild, rel)
		} else {
			workspace = clean
			issues = append(issues, domain.Issue{Code: "FIELD_NOT_PORTABLE", Source: &record.Source, Field: "cwd",
				Message: "working directory outside the source workspace was preserved as an absolute path", Retryable: false})
		}
	}

	projectTarget := ""
	if record.Project != "" {
		projectTarget = r.run.committedByFirstPart["project|"+record.Project]
	}

	// Build the message tail. Unknown roles already never arrive (the reader
	// issues them out); kind mapping follows the contract, and an
	// unbuildable message blocks only itself.
	messages := []entity.Message{}
	blocked := int64(0)
	for _, message := range record.Messages {
		built, buildIssues, err := r.buildMessage(record, message)
		issues = append(issues, buildIssues...)
		if err != nil {
			blocked++
			continue
		}
		messages = append(messages, built)
	}
	derived.messagesImported = int64(len(messages))
	derived.messagesBlocked += blocked

	usage := repoconversation.ImportedUsage{}
	usageKeys := map[string]bool{}
	var usageRaw map[string]json.RawMessage
	if err := json.Unmarshal(record.Usage, &usageRaw); err == nil {
		for key := range usageRaw {
			usageKeys[key] = true
		}
		var decoded struct {
			InputTokens       int `json:"inputTokens"`
			OutputTokens      int `json:"outputTokens"`
			CachedReadTokens  int `json:"cachedReadTokens"`
			CachedWriteTokens int `json:"cachedWriteTokens"`
		}
		if err := json.Unmarshal(record.Usage, &decoded); err == nil {
			usage.InputTokens = decoded.InputTokens
			usage.OutputTokens = decoded.OutputTokens
			usage.CacheReadTokens = decoded.CachedReadTokens
			usage.CacheWriteTokens = decoded.CachedWriteTokens
		}
		delete(usageKeys, "inputTokens")
		delete(usageKeys, "outputTokens")
		delete(usageKeys, "cachedReadTokens")
		delete(usageKeys, "cachedWriteTokens")
	}
	if len(usageKeys) > 0 {
		keys := []string{}
		for key := range usageKeys {
			keys = append(keys, key)
		}
		issues = append(issues, domain.Issue{Code: "FIELD_NOT_PORTABLE", Source: &record.Source, Field: "usage." + strings.Join(keys, ","),
			Message: "usage counters have no exact target equivalent and were not imported", Retryable: false})
	}

	routing, err := decodeRouting(record.Routing)
	if err != nil {
		issues = append(issues, domain.Issue{Code: "FIELD_NOT_PORTABLE", Source: &record.Source, Field: "routing_json",
			Message: "routing options cannot be represented and were not imported", Retryable: false})
	}
	options, err := decodeConfigSelections(record.ConfigOptions)
	if err != nil {
		issues = append(issues, domain.Issue{Code: "FIELD_NOT_PORTABLE", Source: &record.Source, Field: "config_options_json",
			Message: "agent options cannot be represented and were not imported", Retryable: false})
	}

	write := func() error {
		room := repoconversation.ImportedRoom{
			ID: targetID, Title: record.Title, Label: label, AgentID: agentTarget, ProjectID: projectTarget,
			Workspace: workspace, ModelID: record.Model, Environment: "local", Pinned: record.Pinned,
			AgentOptions: options, Routing: routing, Usage: usage,
			CreatedAt: time.UnixMilli(record.CreatedAtMs).UTC(), UpdatedAt: time.UnixMilli(record.UpdatedAtMs).UTC(),
			Messages: messages,
		}
		return r.conversations.Import(ctx, room)
	}
	object, err := r.importObject(ctx, domain.SurfaceConversations, record.Source, target, write, r.conversations.ImportDigest)
	return object, derived, issues, err
}

// buildMessage maps one source row onto the target entity. Content stays
// opaque except for the documented kind shapes; anything unbuildable blocks
// only this message.
func (r *Repository) buildMessage(conversation domain.ConversationRecord, record domain.MessageRecord) (entity.Message, []domain.Issue, error) {
	issues := []domain.Issue{}
	canonical, err := conversation.Source.Canonical()
	if err != nil {
		return entity.Message{}, issues, err
	}
	idInput := append([]byte("messages|"), canonical...)
	idInput = append(idInput, []byte(fmt.Sprintf("|%d", record.Seq))...)
	targetID := domain.DeterministicID(domain.TargetPrefix("message"), idInput)

	var role enum.Role
	switch record.Role {
	case "user":
		role = enum.RoleUser
	case "assistant":
		role = enum.RoleAssistant
	case "system":
		role = enum.RoleSystem
	default:
		issues = append(issues, domain.Issue{Code: "UNSUPPORTED_FIELD", Source: &record.Source, Field: "role",
			Message: "message role has no exact target equivalent", Retryable: false})
		return entity.Message{}, issues, errItemFailure
	}

	content := record.Text
	kind := record.Kind
	if kind == "" {
		kind = "text"
	}
	var parts []entity.MessagePart
	var toolCalls []entity.ToolCall
	switch kind {
	case "text":
		// content is the text itself.
	case "thought":
		if record.Role == "assistant" {
			parts = append(parts, entity.MessagePart{Kind: entity.MessagePartReasoning, Text: record.Text})
			content = ""
		}
	case "tool":
		var payload struct {
			ToolCallID string          `json:"toolCallId"`
			ID         string          `json:"id"`
			Name       string          `json:"name"`
			Title      string          `json:"title"`
			RawInput   json.RawMessage `json:"rawInput"`
			Input      json.RawMessage `json:"input"`
			RawOutput  json.RawMessage `json:"rawOutput"`
			Output     json.RawMessage `json:"output"`
			Status     string          `json:"status"`
			Failed     bool            `json:"failed"`
		}
		if err := json.Unmarshal(record.Content, &payload); err != nil {
			issues = append(issues, domain.Issue{Code: "UNSUPPORTED_FIELD", Source: &record.Source, Field: "content_json",
				Message: "tool call payload cannot be decoded; the message was imported as text", Retryable: false})
		} else {
			callID := payload.ToolCallID
			if callID == "" {
				callID = payload.ID
			}
			name := payload.Name
			if name == "" {
				name = payload.Title
			}
			input := payload.RawInput
			if len(input) == 0 {
				input = payload.Input
			}
			output := payload.RawOutput
			if len(output) == 0 {
				output = payload.Output
			}
			if callID != "" && name != "" {
				call, callErr := entity.NewToolCall(callID, name, string(input), enum.TooltypeDelegated)
				if callErr == nil {
					if len(output) > 0 {
						call.SetStoredOutput(string(output), "")
					}
					if payload.Failed || payload.Status == "failed" {
						call.SetFailed(true)
					}
					call.SetCallAt(time.UnixMilli(record.CreatedAtMs).UTC())
					toolCalls = append(toolCalls, call)
					parts = append(parts, entity.MessagePart{Kind: entity.MessagePartToolCall, ToolCallID: callID})
					content = ""
				}
			} else {
				issues = append(issues, domain.Issue{Code: "UNSUPPORTED_FIELD", Source: &record.Source, Field: "content_json",
					Message: "tool call payload lacks its id or name; the message was imported as text", Retryable: false})
			}
		}
	case "error", "notice", "system":
		role = enum.RoleSystem
	default:
		issues = append(issues, domain.Issue{Code: "UNSUPPORTED_FIELD", Source: &record.Source, Field: "kind",
			Message: "message kind has no exact target equivalent", Retryable: false})
		return entity.Message{}, issues, errItemFailure
	}

	message, err := entity.NewMessage(role, content)
	if err != nil {
		return entity.Message{}, issues, errItemFailure
	}
	message.SetID(targetID)
	message.SetCreatedAt(time.UnixMilli(record.CreatedAtMs).UTC())
	if len(parts) > 0 {
		if content != "" {
			parts = append([]entity.MessagePart{{Kind: entity.MessagePartText, Text: content}}, parts...)
		}
		message.SetParts(parts)
	}
	for _, call := range toolCalls {
		if err := message.AddToolCall(call); err != nil {
			issues = append(issues, domain.Issue{Code: "UNSUPPORTED_FIELD", Source: &record.Source, Field: "content_json",
				Message: "tool call cannot be attached; the message was imported as text", Retryable: false})
		}
	}
	// Upload references become upload://<target-id> attachments. The target
	// id is deterministic, but the reference is only written when the upload
	// is committed in the ID map — a missing one is dropped with an issue
	// rather than left dangling.
	for _, upload := range record.Attachments {
		uploadTargetID, err := surfaceTargetID(domain.SurfaceUploads, "upload", upload.Source)
		if err != nil {
			continue
		}
		committed := r.run.committedTargets["upload/"+uploadTargetID]
		if !committed {
			issues = append(issues, domain.Issue{Code: "DEPENDENCY_MISSING", Source: &record.Source, Field: "attachments",
				Message: "referenced upload was not imported; the reference was dropped", Retryable: false})
			continue
		}
		attachment, err := valueobject.NewAttachment("upload://"+uploadTargetID, upload.MediaType)
		if err != nil {
			issues = append(issues, domain.Issue{Code: "UNSUPPORTED_FIELD", Source: &record.Source, Field: "attachments",
				Message: "upload media type cannot be represented; the reference was dropped", Retryable: false})
			continue
		}
		attachment.SetName(upload.Name)
		attachment.SetSHA256(upload.SHA256)
		message.AddAttachment(attachment)
	}
	return message, issues, nil
}

func decodeRouting(raw json.RawMessage) (*valueobject.Routing, error) {
	if len(raw) == 0 || string(raw) == "{}" {
		return nil, nil
	}
	var routing valueobject.Routing
	if err := json.Unmarshal(raw, &routing); err != nil {
		return nil, err
	}
	if !routing.ReplyToOrigin && !routing.MirrorFinal && !routing.NotifyApprovals {
		return nil, nil
	}
	return &routing, nil
}

func decodeConfigSelections(raw json.RawMessage) (valueobject.ConfigSelections, error) {
	if len(raw) == 0 || string(raw) == "[]" || string(raw) == "{}" {
		return nil, nil
	}
	var selections valueobject.ConfigSelections
	if err := json.Unmarshal(raw, &selections); err != nil {
		return nil, err
	}
	if err := selections.Validate(); err != nil {
		return nil, err
	}
	return selections, nil
}
