package repoconversation

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/repository/filemigration"
)

// storedInjectionType is the tooltype string released versions wrote on
// hydration records. The enum value is gone — the migration is what
// retires the stored shape, so the literal lives here, not in enum.
const storedInjectionType = "injection"

// FileMigrationSteps is the conversation store's owed file steps, in
// version order — wire.go hands them to filemigration.Run at serve
// startup, after the storage lease and before any repository exists.
func FileMigrationSteps() []filemigration.Step {
	return []filemigration.Step{{
		Version: 1,
		Name:    "injection_to_reminder",
		Apply:   migrateInjectionToReminder,
	}}
}

// migrateInjectionToReminder carries stored injection records into the
// harness-reminder shape #191 introduced: a message whose calls are all
// injections becomes one user-role harness line wearing the shared
// reminder envelope — one Context record per call, in call order, inside
// a single envelope; a mixed message drops only its injection calls.
// tool_output patches and message_part lines belonging to removed calls
// drop with them, and inline parts referencing them are filtered. meta.json
// counters are untouched — the conversion is in place, so every count
// still names the same messages.
//
// Idempotent by construction: a second run finds no "injection" type and
// rewrites nothing, so no backup is written. Each changed file is copied
// to backupDir under its <convID>/<file> path before the atomic rewrite.
func migrateInjectionToReminder(ctx context.Context, storageDir, backupDir string) error {
	root := filepath.Join(storageDir, "conversations")
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // fresh install — no rooms yet
		}
		return err
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !e.IsDir() {
			continue
		}
		if err := migrateConversationInjections(filepath.Join(root, e.Name()), backupDir, e.Name()); err != nil {
			return fmt.Errorf("conversation %s: %w", e.Name(), err)
		}
	}
	return nil
}

// migCall is the slice of a stored tool call the conversion reads.
type migCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Input     string `json:"input"`
	Output    string `json:"output"`
	OutputSet bool   `json:"outputSet"`
	Type      string `json:"type"`
}

// migEnvelope is the line-level routing fields. Data and Part stay raw:
// untouched fields round-trip byte-for-byte, and omitempty keeps a
// rewritten message line in the {"type","data"} shape it was written in.
type migEnvelope struct {
	Type   string          `json:"type"`
	CallID string          `json:"callId,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
	Part   json.RawMessage `json:"part,omitempty"`
}

// historyFiles lists a room's JSONL-family files in stream order: the
// sealed segments ascending, the live tail, then the rewrite family's
// payload and parked segments — alternate copies of the same stream a
// crashed Compact or edit may still be holding. Each is converted
// independently so whichever copy repair publishes is already migrated.
func historyFiles(dir string) ([]string, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	numeric := func(name, suffix string) (int, bool) {
		if !strings.HasSuffix(name, suffix) {
			return 0, false
		}
		n, err := strconv.Atoi(strings.TrimSuffix(name, suffix))
		return n, err == nil
	}
	var segs, parked []string
	var payload, active string
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		switch {
		case name == activeFile:
			active = filepath.Join(dir, name)
		case name == rewritePayload:
			payload = filepath.Join(dir, name)
		default:
			if _, ok := numeric(name, ".jsonl"+rewriteParkSuffix); ok {
				parked = append(parked, filepath.Join(dir, name))
			} else if _, ok := numeric(name, ".jsonl"); ok {
				segs = append(segs, filepath.Join(dir, name))
			}
		}
	}
	sort.Slice(segs, func(i, j int) bool {
		ai, _ := strconv.Atoi(strings.TrimSuffix(filepath.Base(segs[i]), ".jsonl"))
		aj, _ := strconv.Atoi(strings.TrimSuffix(filepath.Base(segs[j]), ".jsonl"))
		return ai < aj
	})
	sort.Slice(parked, func(i, j int) bool {
		ai, _ := strconv.Atoi(strings.TrimSuffix(filepath.Base(parked[i]), ".jsonl"+rewriteParkSuffix))
		aj, _ := strconv.Atoi(strings.TrimSuffix(filepath.Base(parked[j]), ".jsonl"+rewriteParkSuffix))
		return ai < aj
	})
	var files []string
	files = append(files, segs...)
	if active != "" {
		files = append(files, active)
	}
	if payload != "" {
		files = append(files, payload)
	}
	files = append(files, parked...)
	return files, nil
}

// migrateConversationInjections converts one room directory. removed
// gathers every injection call id the room's files carry — canonical
// stream and rewrite family alike — and patchOut the latest tool_output
// each was patched with, so the reminder body reads what the model last
// saw. Patches follow their message in stream order, so one ordered scan
// resolves both.
func migrateConversationInjections(dir, backupDir, convID string) error {
	files, err := historyFiles(dir)
	if err != nil {
		return err
	}
	removed := map[string]bool{}
	patchOut := map[string]string{}
	for _, path := range files {
		lines, err := readLines(path)
		if err != nil {
			return err
		}
		for _, raw := range lines {
			var env migEnvelope
			if err := json.Unmarshal(raw, &env); err != nil {
				return fmt.Errorf("%s: corrupt line: %w", filepath.Base(path), err)
			}
			switch env.Type {
			case lineMessage:
				for _, c := range messageCalls(env.Data) {
					if c.Type == storedInjectionType {
						removed[c.ID] = true
					}
				}
			case lineToolOutput:
				if removed[env.CallID] {
					var patch struct {
						Output string `json:"output"`
					}
					if err := json.Unmarshal(raw, &patch); err == nil {
						patchOut[env.CallID] = patch.Output
					}
				}
			}
		}
	}
	if len(removed) == 0 {
		return nil
	}

	converted, mixed := 0, 0
	for _, path := range files {
		lines, err := readLines(path)
		if err != nil {
			return err
		}
		out, changed, c, m, err := rewriteInjectionLines(lines, removed, patchOut)
		if err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
		converted += c
		mixed += m
		if !changed {
			continue
		}
		if err := backupMigrationFile(backupDir, convID, path); err != nil {
			return err
		}
		var b strings.Builder
		for _, line := range out {
			b.Write(line)
			b.WriteByte('\n')
		}
		if err := writeFileAtomic(path, []byte(b.String()), 0o600); err != nil {
			return err
		}
	}
	if converted+mixed > 0 {
		slog.Info("file migration injection_to_reminder",
			"conversation", convID, "reminders", converted, "mixedMessages", mixed)
	}
	return nil
}

// messageCalls decodes a message line's toolCalls, tolerating the
// absent-or-null shapes older files carry.
func messageCalls(data json.RawMessage) []migCall {
	if len(data) == 0 || string(data) == "null" {
		return nil
	}
	var d struct {
		ToolCalls []migCall `json:"toolCalls"`
	}
	if err := json.Unmarshal(data, &d); err != nil {
		return nil
	}
	return d.ToolCalls
}

// rewriteInjectionLines applies the conversion to one file's lines,
// returning the kept lines, whether anything changed, and the counts of
// converted and mixed messages. Messages whose calls are all injections
// become harness reminders; mixed messages keep their non-injection
// calls; tool_output and message_part lines belonging to removed calls
// drop.
func rewriteInjectionLines(lines [][]byte, removed map[string]bool, patchOut map[string]string) ([][]byte, bool, int, int, error) {
	changed := false
	converted, mixed := 0, 0
	out := make([][]byte, 0, len(lines))
	for _, raw := range lines {
		var env migEnvelope
		if err := json.Unmarshal(raw, &env); err != nil {
			return nil, false, 0, 0, fmt.Errorf("corrupt line: %w", err)
		}
		switch env.Type {
		case lineMessage:
			line, c, m, ch, err := rewriteInjectionMessage(raw, &env, removed, patchOut)
			if err != nil {
				return nil, false, 0, 0, err
			}
			converted += c
			mixed += m
			changed = changed || ch
			out = append(out, line)
		case lineToolOutput:
			if removed[env.CallID] {
				changed = true
				continue
			}
			out = append(out, raw)
		case lineMessagePart:
			if partTargetsRemovedCall(env.Part, removed) {
				changed = true
				continue
			}
			out = append(out, raw)
		default:
			out = append(out, raw)
		}
	}
	return out, changed, converted, mixed, nil
}

// rewriteInjectionMessage converts one message line. All-injection
// messages become one harness reminder — same id, same position — with
// one Context record per call joined by a blank line inside a single
// envelope; mixed messages shed only their injection calls.
func rewriteInjectionMessage(raw []byte, env *migEnvelope, removed map[string]bool, patchOut map[string]string) ([]byte, int, int, bool, error) {
	if len(env.Data) == 0 {
		return raw, 0, 0, false, nil
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(env.Data, &data); err != nil {
		return raw, 0, 0, false, nil // not a message-shaped record — leave it
	}
	rawCalls, ok := data["toolCalls"]
	if !ok {
		return raw, 0, 0, false, nil
	}
	var calls []json.RawMessage
	if err := json.Unmarshal(rawCalls, &calls); err != nil || len(calls) == 0 {
		return raw, 0, 0, false, nil
	}
	var injection []migCall
	kept := make([]json.RawMessage, 0, len(calls))
	for _, rc := range calls {
		var c migCall
		if err := json.Unmarshal(rc, &c); err != nil {
			return raw, 0, 0, false, nil
		}
		if c.Type == storedInjectionType {
			injection = append(injection, c)
		} else {
			kept = append(kept, rc)
		}
	}
	if len(injection) == 0 {
		return raw, 0, 0, false, nil
	}
	if len(kept) > 0 {
		filtered, err := json.Marshal(kept)
		if err != nil {
			return nil, 0, 0, false, err
		}
		data["toolCalls"] = filtered
	} else {
		records := make([]string, 0, len(injection))
		for _, c := range injection {
			records = append(records, entity.RecordReminder(c.Name, reminderBody(c, patchOut)))
		}
		role, _ := json.Marshal(enum.RoleUser.String())
		userType, _ := json.Marshal(enum.LLMUserTypeHarness.String())
		content, _ := json.Marshal(entity.ReminderText(strings.Join(records, "\n\n")))
		data["role"] = role
		data["userType"] = userType
		data["content"] = content
		delete(data, "toolCalls")
	}
	dropRemovedPartRefs(data, removed)
	newData, err := json.Marshal(data)
	if err != nil {
		return nil, 0, 0, false, err
	}
	env.Data = newData
	out, err := json.Marshal(env)
	if err != nil {
		return nil, 0, 0, false, err
	}
	if len(kept) > 0 {
		return out, 0, 1, true, nil
	}
	return out, 1, 0, true, nil
}

// reminderBody is the record text the model last saw: a later
// tool_output patch wins over the inline output, and a call that never
// got an output falls back to its input rather than dropping silently.
func reminderBody(c migCall, patchOut map[string]string) string {
	if out, ok := patchOut[c.ID]; ok {
		return out
	}
	if c.OutputSet {
		return c.Output
	}
	if c.Output != "" {
		return c.Output
	}
	return c.Input
}

// dropRemovedPartRefs filters inline message parts that reference a
// removed call, mirroring the message_part line drops.
func dropRemovedPartRefs(data map[string]json.RawMessage, removed map[string]bool) {
	raw, ok := data["parts"]
	if !ok {
		return
	}
	var parts []json.RawMessage
	if err := json.Unmarshal(raw, &parts); err != nil {
		return
	}
	var kept []json.RawMessage
	for _, p := range parts {
		var part struct {
			ToolCallID string `json:"toolCallId"`
		}
		if err := json.Unmarshal(p, &part); err == nil && part.ToolCallID != "" && removed[part.ToolCallID] {
			continue
		}
		kept = append(kept, p)
	}
	if len(kept) == len(parts) {
		return
	}
	if len(kept) == 0 {
		delete(data, "parts")
		return
	}
	filtered, err := json.Marshal(kept)
	if err == nil {
		data["parts"] = filtered
	}
}

// partTargetsRemovedCall reports whether a message_part patch points at
// a call the conversion removed.
func partTargetsRemovedCall(raw json.RawMessage, removed map[string]bool) bool {
	if len(raw) == 0 {
		return false
	}
	var part struct {
		ToolCallID string `json:"toolCallId"`
	}
	if err := json.Unmarshal(raw, &part); err != nil {
		return false
	}
	return part.ToolCallID != "" && removed[part.ToolCallID]
}

// backupMigrationFile copies the file's original bytes under
// backupDir/<convID>/<name> before the rewrite — the pre-migration
// record the ledger's audit trail points back to.
func backupMigrationFile(backupDir, convID, path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	dst := filepath.Join(backupDir, convID, filepath.Base(path))
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	return writeFileAtomic(dst, raw, 0o600)
}
