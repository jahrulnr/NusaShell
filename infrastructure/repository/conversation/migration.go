package repoconversation

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/repository/filemigration"
)

// storedInjectionType is the tooltype string released versions wrote on
// hydration records. The enum value is gone — the migration is what
// retires the stored shape, so the literal lives here, not in enum.
const storedInjectionType = "injection"

// storedWorkerIndex is the reverse index released versions kept beside the
// rooms (parent room id → worker rooms). The worker feature is gone; the
// migration retires the file, so the literal lives here, not in a repository
// constant.
const storedWorkerIndex = ".workers.json"

// FileMigrationSteps is the conversation store's owed file steps, in
// version order — wire.go hands them to filemigration.Run at serve
// startup, after the storage lease and before any repository exists.
func FileMigrationSteps() []filemigration.Step {
	return []filemigration.Step{
		{
			Version: 1,
			Name:    "injection_to_reminder",
			Apply:   migrateInjectionToReminder,
		},
		{
			Version: 2,
			Name:    "steer_part_identity",
			Apply:   migrateSteerPartIdentity,
		},
		{
			Version: 3,
			Name:    "agent_options_map_to_list",
			Apply:   migrateAgentOptionsToList,
		},
		{
			Version: 4,
			Name:    "browser_recording_takeout",
			Apply:   migrateBrowserRecordingTakeout,
		},
		{
			Version: 6,
			Name:    "agent_options_by_model",
			Apply:   migrateAgentOptionsByModel,
		},
		{
			Version: 7,
			Name:    "dispatch_provenance",
			Apply:   migrateDispatchProvenance,
		},
		{
			Version: 8,
			Name:    "worker_takeout",
			Apply:   migrateWorkerTakeout,
		},
		{
			Version: 10,
			Name:    "skill_loop_takeout",
			Apply:   migrateSkillLoopTakeout,
		},
		{
			Version: 11,
			Name:    "watch_room_label",
			Apply:   migrateWatchRoomLabel,
		},
		{
			Version: 12,
			Name:    "completion_hold_from_failure",
			Apply:   migrateCompletionHoldFromFailure,
		},
		{
			Version: 13,
			Name:    "transcript_snapshot_takeout",
			Apply:   migrateTranscriptSnapshotTakeout,
		},
		{
			Version: 14,
			Name:    "one_history",
			Apply:   migrateOneHistory,
		},
		{
			Version: 15,
			Name:    "system_head_takeout",
			Apply:   migrateSystemHeadTakeout,
		},
	}
}

// storedTranscriptSnapshot is the one-file history released versions wrote
// for a fresh agent session. The history folder replaced it.
const storedTranscriptSnapshot = "transcript.jsonl"

// migrateTranscriptSnapshotTakeout removes that file from every room. It is a
// copy of the stored messages, so nothing is backed up; what a room's agents
// need is written again, as the history folder, before their next prompt.
func migrateTranscriptSnapshotTakeout(ctx context.Context, storageDir, _ string) error {
	root := filepath.Join(storageDir, "conversations")
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if err := os.Remove(filepath.Join(root, e.Name(), toolOutputDir, storedTranscriptSnapshot)); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("conversation %s: %w", e.Name(), err)
		}
	}
	return nil
}

// migrateBrowserRecordingTakeout removes the released browser-recording field
// from every stored message copy and then retires the room recording store.
func migrateBrowserRecordingTakeout(ctx context.Context, storageDir, backupDir string) error {
	root := filepath.Join(storageDir, "conversations")
	entries, err := os.ReadDir(root)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !entry.IsDir() {
			continue
		}
		room := filepath.Join(root, entry.Name())
		files, err := historyFiles(room)
		if err != nil {
			return fmt.Errorf("conversation %s: %w", entry.Name(), err)
		}
		for _, path := range files {
			lines, err := readLines(path)
			if err != nil {
				return fmt.Errorf("conversation %s: %w", entry.Name(), err)
			}
			var out strings.Builder
			changed := false
			for _, line := range lines {
				var envelope map[string]json.RawMessage
				if err := json.Unmarshal(line, &envelope); err != nil {
					return fmt.Errorf("%s: corrupt line: %w", filepath.Base(path), err)
				}
				if string(envelope["type"]) == `"message"` {
					var data map[string]json.RawMessage
					if err := json.Unmarshal(envelope["data"], &data); err != nil {
						return fmt.Errorf("%s: corrupt message data: %w", filepath.Base(path), err)
					}
					if raw, ok := data["recording"]; ok {
						changed = true
						var recording struct {
							ID      string `json:"id"`
							Status  string `json:"status"`
							Summary string `json:"summary"`
						}
						if err := json.Unmarshal(raw, &recording); err != nil {
							return fmt.Errorf("%s: corrupt recording reference: %w", filepath.Base(path), err)
						}
						var content string
						_ = json.Unmarshal(data["content"], &content)
						var attachments, annotations []json.RawMessage
						_ = json.Unmarshal(data["attachments"], &attachments)
						_ = json.Unmarshal(data["annotations"], &annotations)
						if strings.TrimSpace(content) == "" && len(attachments) == 0 && len(annotations) == 0 && recording.ID != "" {
							content = "Browser recording " + recording.ID
							if recording.Status != "" {
								content += " (" + recording.Status + ")"
							}
							if summary := strings.TrimSpace(recording.Summary); summary != "" {
								content += "\n\n" + summary
							}
							encoded, _ := json.Marshal(content)
							data["content"] = encoded
						}
						delete(data, "recording")
						encoded, err := json.Marshal(data)
						if err != nil {
							return err
						}
						envelope["data"] = encoded
						line, err = json.Marshal(envelope)
						if err != nil {
							return err
						}
					}
				}
				out.Write(line)
				out.WriteByte('\n')
			}
			if changed {
				if err := backupMigrationFile(backupDir, entry.Name(), path); err != nil {
					return err
				}
				if err := writeFileAtomic(path, []byte(out.String()), 0o600); err != nil {
					return err
				}
			}
		}
	}
	if err := os.RemoveAll(filepath.Join(storageDir, "recordings")); err != nil {
		return err
	}
	return nil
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

// --- step 2: steer part identity -----------------------------------------

// migrateSteerPartIdentity backfills the join key released versions never
// wrote: a keyless `steer` part on an assistant message pairs with the one
// unclaimed `steer:true` user record of identical content — the folded
// input's own message id — and only when both sides are unique inside the
// stream. Anything ambiguous stays keyless; the client then draws the
// record in its own history place instead of inventing a join.
//
// Streams match independently. The numbered segments and the live tail
// are one logical stream — a message_part patch may target a message an
// earlier segment sealed — while each rewrite payload and parked segment
// is an alternate copy of some era: repair publishes the payload or
// deletes the parked files, so their records never count beside the
// canonical stream, and each is migrated on its own so whichever copy
// survives is already keyed.
//
// Writes touch only the steerInput key of qualifying parts; every other
// field, known or unknown, round-trips untouched, and files with no
// match are not rewritten or backed up — a rerun is a no-op.
func migrateSteerPartIdentity(ctx context.Context, storageDir, backupDir string) error {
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
		if err := migrateConversationSteerParts(ctx, filepath.Join(root, e.Name()), backupDir, e.Name()); err != nil {
			return fmt.Errorf("conversation %s: %w", e.Name(), err)
		}
	}
	return nil
}

// steerMigFile is one JSONL family's lines in stream order.
type steerMigFile struct {
	path  string
	lines [][]byte
}

// steerPartRef locates one kind="steer" part for the write phase: an
// index inside a message line's data.parts, or a whole message_part
// patch line's part object.
type steerPartRef struct {
	file  int
	line  int
	part  int // inline part index; -1 on a patch line
	patch bool
}

// steerSeenPart is one steer-kind part found in assistant context.
type steerSeenPart struct {
	ref   steerPartRef
	text  string
	keyed string // nonempty steerInput already claimed
	skip  bool   // steerInput present but not a plain string — never touch
}

// steerEdit is one matched part write: the part's location plus the
// message id it joins to.
type steerEdit struct {
	part  int
	patch bool
	id    string
}

// pendingSteerPatch is a message_part line collected before roles are
// known; its target's role decides whether it counts as a steer part.
type pendingSteerPatch struct {
	ref       steerPartRef
	messageID string
	part      json.RawMessage
}

// steerScan is everything one logical stream contributes to matching.
type steerScan struct {
	roles    map[string]string // message id → role; "" marks conflicting copies
	userRuns map[string]int    // user message id → record count
	reserved map[string]bool   // message ids keyed parts already claim
	cands    map[string]string // candidate id → content (steer:true user records)
	parts    []steerSeenPart
	pending  []pendingSteerPatch
}

// migrateConversationSteerParts migrates one room directory: the
// canonical stream as a unit, then each rewrite-family file alone.
func migrateConversationSteerParts(ctx context.Context, dir, backupDir, convID string) error {
	files, err := historyFiles(dir)
	if err != nil {
		return err
	}
	var canonical, alternates []string
	for _, f := range files {
		base := filepath.Base(f)
		if base == rewritePayload || strings.HasSuffix(base, rewriteParkSuffix) {
			alternates = append(alternates, f)
		} else {
			canonical = append(canonical, f)
		}
	}
	groups := make([][]string, 0, len(alternates)+1)
	if len(canonical) > 0 {
		groups = append(groups, canonical)
	}
	for _, f := range alternates {
		groups = append(groups, []string{f})
	}
	written := 0
	for _, group := range groups {
		if err := ctx.Err(); err != nil {
			return err
		}
		stream, err := readSteerStream(group)
		if err != nil {
			return err
		}
		sc, err := scanSteerStream(stream)
		if err != nil {
			return err
		}
		n, err := writeSteerAssignments(stream, sc, backupDir, convID)
		if err != nil {
			return err
		}
		written += n
	}
	if written > 0 {
		slog.Info("file migration steer_part_identity",
			"conversation", convID, "parts", written)
	}
	return nil
}

// readSteerStream slurps a group's files in stream order.
func readSteerStream(paths []string) ([]steerMigFile, error) {
	files := make([]steerMigFile, 0, len(paths))
	for _, path := range paths {
		lines, err := readLines(path)
		if err != nil {
			return nil, err
		}
		files = append(files, steerMigFile{path: path, lines: lines})
	}
	return files, nil
}

// scanSteerStream collects candidates, claimed ids, and steer parts from
// one logical stream. Message lines resolve roles, user-id duplicates,
// and inline parts in a single pass; patch lines wait for the complete
// role map so a part counts only when its target is an assistant
// message in this stream.
func scanSteerStream(files []steerMigFile) (*steerScan, error) {
	sc := &steerScan{
		roles:    map[string]string{},
		userRuns: map[string]int{},
		reserved: map[string]bool{},
		cands:    map[string]string{},
	}
	for fi := range files {
		for li, raw := range files[fi].lines {
			env, err := steerLineObject(raw)
			if err != nil {
				return nil, fmt.Errorf("%s:%d: %w", filepath.Base(files[fi].path), li+1, err)
			}
			switch steerRawString(env["type"]) {
			case lineMessage:
				if err := sc.scanSteerMessage(env, steerPartRef{file: fi, line: li}); err != nil {
					return nil, fmt.Errorf("%s:%d: %w", filepath.Base(files[fi].path), li+1, err)
				}
			case lineMessagePart:
				sc.pending = append(sc.pending, pendingSteerPatch{
					ref:       steerPartRef{file: fi, line: li, part: -1, patch: true},
					messageID: steerRawString(env["messageId"]),
					part:      env["part"],
				})
			}
		}
	}
	for _, p := range sc.pending {
		pm, ok := steerRawObject(p.part)
		if !ok || steerRawString(pm["kind"]) != entity.MessagePartSteer {
			continue
		}
		text, keyed, skip := classifySteerPart(pm)
		if keyed != "" {
			sc.reserved[keyed] = true
		}
		if sc.roles[p.messageID] != enum.RoleAssistant.String() {
			continue // target missing, conflicted, or not an assistant message
		}
		sc.parts = append(sc.parts, steerSeenPart{ref: p.ref, text: text, keyed: keyed, skip: skip})
	}
	return sc, nil
}

// scanSteerMessage reads one message line: the id→role index every patch
// resolves against, the user-id run count that makes duplicates
// ambiguous, the steer:true candidates, and every inline steer part —
// keyed parts reserve their ids wherever they sit, while only
// assistant-context parts can pair.
func (sc *steerScan) scanSteerMessage(env map[string]json.RawMessage, ref steerPartRef) error {
	data, ok := steerRawObject(env["data"])
	if !ok {
		return nil // not a message-shaped record — nothing to match here
	}
	id := steerRawString(data["id"])
	role := steerRawString(data["role"])
	if id != "" {
		switch prev, seen := sc.roles[id]; {
		case !seen:
			sc.roles[id] = role
		case prev != role:
			sc.roles[id] = "" // conflicting copies — a patch can't trust the role
		}
	}
	if role == enum.RoleUser.String() && id != "" {
		sc.userRuns[id]++
		if steerRawBool(data["steer"]) {
			sc.cands[id] = steerRawString(data["content"])
		}
	}
	var parts []json.RawMessage
	if raw, ok := data["parts"]; !ok || json.Unmarshal(raw, &parts) != nil {
		return nil
	}
	for i, praw := range parts {
		pm, ok := steerRawObject(praw)
		if !ok || steerRawString(pm["kind"]) != entity.MessagePartSteer {
			continue
		}
		text, keyed, skip := classifySteerPart(pm)
		if keyed != "" {
			sc.reserved[keyed] = true
		}
		if role != enum.RoleAssistant.String() {
			continue
		}
		pref := ref
		pref.part = i
		sc.parts = append(sc.parts, steerSeenPart{ref: pref, text: text, keyed: keyed, skip: skip})
	}
	return nil
}

// classifySteerPart reads one steer part's text and steerInput state:
// keyed (its id joins the reserved set), keyless, or untouchable.
func classifySteerPart(pm map[string]json.RawMessage) (text, keyed string, skip bool) {
	text = steerRawString(pm["text"])
	raw, ok := pm["steerInput"]
	if !ok {
		return text, "", false
	}
	if err := json.Unmarshal(raw, &keyed); err != nil {
		return text, "", true // present but not a plain string — never overwrite
	}
	return text, keyed, false
}

// assign pairs each keyless part with a candidate only when the text has
// exactly one unclaimed candidate record and exactly one keyless part —
// the one-to-one exact-text rule the migration decision fixed. Reserved
// ids (already keyed), duplicated user ids, and repeated texts on either
// side all leave the part keyless.
func (sc *steerScan) assign() map[steerPartRef]string {
	candByText := map[string][]string{}
	for id, content := range sc.cands {
		if sc.userRuns[id] != 1 || sc.reserved[id] {
			continue
		}
		candByText[content] = append(candByText[content], id)
	}
	keylessByText := map[string][]steerPartRef{}
	for _, p := range sc.parts {
		if p.keyed != "" || p.skip {
			continue
		}
		keylessByText[p.text] = append(keylessByText[p.text], p.ref)
	}
	out := map[steerPartRef]string{}
	for text, refs := range keylessByText {
		cands := candByText[text]
		if len(cands) == 1 && len(refs) == 1 {
			out[refs[0]] = cands[0]
		}
	}
	return out
}

// writeSteerAssignments applies the stream's matches file by file:
// backup, surgical rewrite of only the matched lines, atomic publish.
func writeSteerAssignments(files []steerMigFile, sc *steerScan, backupDir, convID string) (int, error) {
	assigns := sc.assign()
	if len(assigns) == 0 {
		return 0, nil
	}
	byFile := map[int]map[int][]steerEdit{}
	for ref, id := range assigns {
		if byFile[ref.file] == nil {
			byFile[ref.file] = map[int][]steerEdit{}
		}
		byFile[ref.file][ref.line] = append(byFile[ref.file][ref.line], steerEdit{part: ref.part, patch: ref.patch, id: id})
	}
	written := 0
	for fi, f := range files {
		lineEdits := byFile[fi]
		if len(lineEdits) == 0 {
			continue
		}
		out := make([][]byte, 0, len(f.lines))
		for li, raw := range f.lines {
			if es, ok := lineEdits[li]; ok {
				next, err := applySteerEdits(raw, es)
				if err != nil {
					return 0, fmt.Errorf("%s:%d: %w", filepath.Base(f.path), li+1, err)
				}
				out = append(out, next)
				written += len(es)
			} else {
				out = append(out, raw)
			}
		}
		if err := backupMigrationFile(backupDir, convID, f.path); err != nil {
			return 0, err
		}
		if err := writeFileAtomic(f.path, joinLines(out), 0o600); err != nil {
			return 0, err
		}
	}
	return written, nil
}

// applySteerEdits rewrites one line adding steerInput to each matched
// part. The line decodes into raw-message maps, so unknown fields at
// every level — envelope, data, part — survive verbatim.
func applySteerEdits(raw []byte, edits []steerEdit) ([]byte, error) {
	env, err := steerLineObject(raw)
	if err != nil {
		return nil, err
	}
	for _, e := range edits {
		key, _ := json.Marshal(e.id)
		if e.patch {
			part, ok := steerRawObject(env["part"])
			if !ok {
				return nil, fmt.Errorf("message_part line has no part object")
			}
			part["steerInput"] = key
			if env["part"], err = json.Marshal(part); err != nil {
				return nil, err
			}
			continue
		}
		data, ok := steerRawObject(env["data"])
		if !ok {
			return nil, fmt.Errorf("message line has no data object")
		}
		var parts []json.RawMessage
		if err := json.Unmarshal(data["parts"], &parts); err != nil || e.part >= len(parts) {
			return nil, fmt.Errorf("message line has no parts[%d]", e.part)
		}
		part, ok := steerRawObject(parts[e.part])
		if !ok {
			return nil, fmt.Errorf("parts[%d] is not an object", e.part)
		}
		part["steerInput"] = key
		if parts[e.part], err = json.Marshal(part); err != nil {
			return nil, err
		}
		if data["parts"], err = json.Marshal(parts); err != nil {
			return nil, err
		}
		if env["data"], err = json.Marshal(data); err != nil {
			return nil, err
		}
	}
	return json.Marshal(env)
}

// steerLineObject decodes one JSONL line into its top-level object.
func steerLineObject(raw []byte) (map[string]json.RawMessage, error) {
	var env map[string]json.RawMessage
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, err
	}
	return env, nil
}

// steerRawObject decodes a raw value into an object, reporting absence
// and non-object shapes alike as not-ok so callers skip them.
func steerRawObject(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, false
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, false
	}
	return m, true
}

func steerRawString(raw json.RawMessage) string {
	var s string
	if len(raw) == 0 {
		return ""
	}
	_ = json.Unmarshal(raw, &s)
	return s
}

func steerRawBool(raw json.RawMessage) bool {
	var b bool
	if len(raw) == 0 {
		return false
	}
	_ = json.Unmarshal(raw, &b)
	return b
}

// --- step 3: agent options map to list -------------------------------------

// migrateAgentOptionsToList rewrites the agentOptions shape versions
// 0.1.0 and 0.1.1 stored — a JSON object of option id to value — into
// the ordered pick list the current record type reads:
// [{"id","value"}]. Those releases' rooms fail meta decode outright, so
// this step is what lets them boot; it is the only converter — the read
// path keeps the strict shape.
//
// meta.json is machine-written and compact, but the rewrite still keeps
// every other member in place: the file is walked as ordered key/value
// pairs and only the agentOptions value is replaced, so unrelated fields
// keep both their order and their exact bytes. An absent key, a JSON
// array, null, or any non-object value means the file already holds the
// current shape — or nothing this step recognizes — and stays
// byte-identical, so a second run writes nothing and backs nothing up.
// A map value that is not a JSON string is corruption the released
// writer could not produce: the step stops on it, naming the room and
// the key, rather than guessing.
func migrateAgentOptionsToList(ctx context.Context, storageDir, backupDir string) error {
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
		if err := migrateConversationAgentOptions(filepath.Join(root, e.Name()), backupDir, e.Name()); err != nil {
			return fmt.Errorf("conversation %s: %w", e.Name(), err)
		}
	}
	return nil
}

// metaKV is one top-level meta.json member: the key and its value's raw
// bytes, kept in file order so a rewrite can replace one member without
// touching the rest.
type metaKV struct {
	key string
	val json.RawMessage
}

// metaObjectPairs decodes a JSON object into its ordered members. Each
// value stays raw — its inner formatting survives — which is what lets
// the step-3 rewrite preserve every field it does not convert.
func metaObjectPairs(raw []byte) ([]metaKV, error) {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, fmt.Errorf("not a JSON object")
	}
	var pairs []metaKV
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := kt.(string)
		if !ok {
			return nil, fmt.Errorf("non-string object key")
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return nil, err
		}
		pairs = append(pairs, metaKV{key: key, val: val})
	}
	if _, err := dec.Token(); err != nil { // the closing '}'
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("data after the top-level object")
	}
	return pairs, nil
}

// migrateConversationAgentOptions converts one room's meta.json. The
// released map shape becomes the pick list sorted by id — an empty map
// keeps the key as an empty list — and the file is backed up before the
// atomic rewrite, matching the other steps.
func migrateConversationAgentOptions(dir, backupDir, convID string) error {
	path := filepath.Join(dir, metaFile)
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil // no meta — nothing to convert
	}
	if err != nil {
		return err
	}
	pairs, err := metaObjectPairs(raw)
	if err != nil {
		return fmt.Errorf("meta.json: %w", err)
	}
	idx := -1
	for i := len(pairs) - 1; i >= 0; i-- { // last member wins, like encoding/json
		if pairs[i].key == "agentOptions" {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil
	}
	var probe any
	if err := json.Unmarshal(pairs[idx].val, &probe); err != nil {
		return fmt.Errorf("agentOptions: %w", err)
	}
	m, ok := probe.(map[string]any)
	if !ok {
		return nil // array, null, or scalar — already the stored shape
	}
	type pick struct {
		ID    string `json:"id"`
		Value string `json:"value"`
	}
	picks := make([]pick, 0, len(m))
	for k, v := range m {
		s, ok := v.(string)
		if !ok {
			return fmt.Errorf("agentOptions.%s: value is not a string", k)
		}
		picks = append(picks, pick{ID: k, Value: s})
	}
	sort.Slice(picks, func(i, j int) bool { return picks[i].ID < picks[j].ID })
	list, err := json.Marshal(picks)
	if err != nil {
		return err
	}
	pairs[idx].val = list
	var b strings.Builder
	b.Grow(len(raw) + 64)
	b.WriteByte('{')
	for i, p := range pairs {
		if i > 0 {
			b.WriteByte(',')
		}
		key, err := json.Marshal(p.key)
		if err != nil {
			return err
		}
		b.Write(key)
		b.WriteByte(':')
		b.Write(p.val)
	}
	b.WriteByte('}')
	if err := backupMigrationFile(backupDir, convID, path); err != nil {
		return err
	}
	if err := writeFileAtomic(path, []byte(b.String()), 0o600); err != nil {
		return err
	}
	slog.Info("file migration agent_options_map_to_list",
		"conversation", convID, "options", len(picks))
	return nil
}

func migrateAgentOptionsByModel(ctx context.Context, storageDir, backupDir string) error {
	root := filepath.Join(storageDir, "conversations")
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if err := migrateConversationAgentOptionsByModel(filepath.Join(root, e.Name()), backupDir, e.Name()); err != nil {
			return fmt.Errorf("conversation %s: %w", e.Name(), err)
		}
	}
	return nil
}

// migrateConversationAgentOptionsByModel copies a released flat agentOptions
// list under the room's current modelId base and removes agentOptions.
func migrateConversationAgentOptionsByModel(dir, backupDir, convID string) error {
	path := filepath.Join(dir, metaFile)
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	pairs, err := metaObjectPairs(raw)
	if err != nil {
		return fmt.Errorf("meta.json: %w", err)
	}
	for _, p := range pairs {
		if p.key == "agentOptionsByModel" {
			return nil
		}
	}
	aoIdx := -1
	modelIdx := -1
	for i, p := range pairs {
		if p.key == "agentOptions" {
			aoIdx = i
		}
		if p.key == "modelId" {
			modelIdx = i
		}
	}
	if aoIdx < 0 {
		return nil
	}
	var probe any
	if err := json.Unmarshal(pairs[aoIdx].val, &probe); err != nil {
		return fmt.Errorf("agentOptions: %w", err)
	}
	if _, ok := probe.([]any); !ok {
		return nil // not the released list shape
	}
	modelID := ""
	if modelIdx >= 0 {
		var mid string
		if err := json.Unmarshal(pairs[modelIdx].val, &mid); err != nil {
			return fmt.Errorf("modelId: %w", err)
		}
		modelID = mid
	}
	base, _ := valueobject.ParseAgentModelID(modelID)
	byModel, err := json.Marshal(map[string]json.RawMessage{base: pairs[aoIdx].val})
	if err != nil {
		return err
	}
	out := make([]metaKV, 0, len(pairs))
	for i, p := range pairs {
		if i == aoIdx {
			continue
		}
		out = append(out, p)
	}
	out = append(out, metaKV{key: "agentOptionsByModel", val: byModel})
	var b strings.Builder
	b.Grow(len(raw) + 128)
	b.WriteByte('{')
	for i, p := range out {
		if i > 0 {
			b.WriteByte(',')
		}
		key, err := json.Marshal(p.key)
		if err != nil {
			return err
		}
		b.Write(key)
		b.WriteByte(':')
		b.Write(p.val)
	}
	b.WriteByte('}')
	if err := backupMigrationFile(backupDir, convID, path); err != nil {
		return err
	}
	if err := writeFileAtomic(path, []byte(b.String()), 0o600); err != nil {
		return err
	}
	slog.Info("file migration agent_options_by_model", "conversation", convID, "model", base)
	return nil
}

// migrateDispatchProvenance marks released automation and board prompts.
// 0.2.1 stored origin automation or board on a user line with an empty
// userType. Those lines become userType dispatch with dispatch {source}.
// The name is unknown and is not guessed. A line that already has a type
// or a sender record is left alone.
func migrateDispatchProvenance(ctx context.Context, storageDir, backupDir string) error {
	root := filepath.Join(storageDir, "conversations")
	entries, err := os.ReadDir(root)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !entry.IsDir() {
			continue
		}
		room := filepath.Join(root, entry.Name())
		files, err := historyFiles(room)
		if err != nil {
			return fmt.Errorf("conversation %s: %w", entry.Name(), err)
		}
		for _, path := range files {
			if err := rewriteDispatchFile(path, backupDir, entry.Name()); err != nil {
				return fmt.Errorf("conversation %s: %w", entry.Name(), err)
			}
		}
	}
	return nil
}

func rewriteDispatchFile(path, backupDir, convID string) error {
	lines, err := readLines(path)
	if err != nil {
		return err
	}
	changed := false
	out := make([][]byte, 0, len(lines))
	for _, line := range lines {
		next, did, err := rewriteDispatchLine(line)
		if err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
		if did {
			changed = true
		}
		out = append(out, next)
	}
	if !changed {
		return nil
	}
	if err := backupMigrationFile(backupDir, convID, path); err != nil {
		return err
	}
	return writeFileAtomic(path, joinLines(out), 0o600)
}

func rewriteDispatchLine(line []byte) ([]byte, bool, error) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(line, &envelope); err != nil {
		return nil, false, fmt.Errorf("corrupt line: %w", err)
	}
	if string(envelope["type"]) != `"message"` {
		return line, false, nil
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(envelope["data"], &data); err != nil {
		return nil, false, fmt.Errorf("corrupt message data: %w", err)
	}
	var role, userType, origin string
	_ = json.Unmarshal(data["role"], &role)
	_ = json.Unmarshal(data["userType"], &userType)
	_ = json.Unmarshal(data["origin"], &origin)
	if role != "user" || (userType != "" && userType != "origin") || (origin != "automation" && origin != "board") {
		return line, false, nil
	}
	for _, key := range []string{"relay", "event", "handoff", "dispatch", "chat"} {
		if _, ok := data[key]; ok {
			return line, false, nil
		}
	}
	data["userType"] = json.RawMessage(`"dispatch"`)
	data["dispatch"] = json.RawMessage(`{"source":"` + origin + `"}`)
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, false, err
	}
	envelope["data"] = raw
	next, err := json.Marshal(envelope)
	if err != nil {
		return nil, false, err
	}
	return next, true, nil
}

// migrateWorkerTakeout turns every released worker room into an ordinary
// thread: the four meta.json keys that made it one go, autoContinue turns off
// so an interrupted worker does not resume with full tools, and the
// .workers.json reverse index is backed up and retired. Message files are not
// touched. A room whose record carries no non-empty workerOf is neither
// rewritten nor backed up, and the index is gone after the first run, so a
// rerun — or a run after a crash between any two writes — finishes the rest
// and changes nothing already converted. Dot-directories are skipped like the
// other meta steps skip them: that includes the .building staging area, whose
// rooms are not rewritten here. A meta.json that does not parse as an object
// fails the step, as it does in agent_options_map_to_list.
func migrateWorkerTakeout(ctx context.Context, storageDir, backupDir string) error {
	root := filepath.Join(storageDir, "conversations")
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if err := migrateConversationWorkerTakeout(filepath.Join(root, e.Name()), backupDir, e.Name()); err != nil {
			return fmt.Errorf("conversation %s: %w", e.Name(), err)
		}
	}
	index := filepath.Join(root, storedWorkerIndex)
	if _, err := os.Stat(index); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if err := backupMigrationFile(backupDir, "", index); err != nil {
		return err
	}
	if err := os.Remove(index); err != nil && !os.IsNotExist(err) {
		return err
	}
	slog.Info("file migration worker_takeout", "index", "removed")
	return nil
}

// migrateConversationWorkerTakeout rewrites one worker room's meta.json: the
// worker link keys go, every other member keeps its value and order, and
// autoContinue becomes "off" in place (appended when the record named none).
func migrateConversationWorkerTakeout(dir, backupDir, convID string) error {
	path := filepath.Join(dir, metaFile)
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil // no meta — nothing to convert
	}
	if err != nil {
		return err
	}
	pairs, err := metaObjectPairs(raw)
	if err != nil {
		return fmt.Errorf("meta.json: %w", err)
	}
	isWorker := false
	for _, p := range pairs {
		if p.key != "workerOf" {
			continue
		}
		var parent string
		if err := json.Unmarshal(p.val, &parent); err != nil {
			return fmt.Errorf("workerOf: %w", err)
		}
		isWorker = parent != "" // last member wins, like encoding/json
	}
	if !isWorker {
		return nil
	}
	out := make([]metaKV, 0, len(pairs))
	autoContinue := false
	for _, p := range pairs {
		switch p.key {
		case "workerOf", "workerGroup", "workerEnvelope", "workerNotify":
			continue
		case "autoContinue":
			out = append(out, metaKV{key: "autoContinue", val: json.RawMessage(`"off"`)})
			autoContinue = true
		default:
			out = append(out, p)
		}
	}
	if !autoContinue {
		out = append(out, metaKV{key: "autoContinue", val: json.RawMessage(`"off"`)})
	}
	var b strings.Builder
	b.Grow(len(raw) + 32)
	b.WriteByte('{')
	for i, p := range out {
		if i > 0 {
			b.WriteByte(',')
		}
		key, err := json.Marshal(p.key)
		if err != nil {
			return err
		}
		b.Write(key)
		b.WriteByte(':')
		b.Write(p.val)
	}
	b.WriteByte('}')
	if err := backupMigrationFile(backupDir, convID, path); err != nil {
		return err
	}
	if err := writeFileAtomic(path, []byte(b.String()), 0o600); err != nil {
		return err
	}
	slog.Info("file migration worker_takeout", "conversation", convID)
	return nil
}

// --- step 10: skill loop takeout --------------------------------------------

// storedSkillResetQuarantine is the hidden sibling a released reset renamed
// the learned root to. The literal lives here for the same reason
// storedWorkerIndex does: the feature is gone and only this step reads it.
const storedSkillResetQuarantine = ".skills-reset-quarantine"

// migrateSkillLoopTakeout retires what the removed skill review pass and
// skill builder left on disk (#512). It moves — by rename into backupDir,
// so backing up and removing are one step — every conversations/<id> whose
// meta.json carries a non-empty reviewOf or a build object, the
// skill-staging folder, every hidden entry directly under skills (the
// .archive the loop's reverts moved skills into, and anything else hidden),
// and a leftover reset quarantine. A missing source is fine; a target that
// already exists means an earlier attempt got partway, and the move finishes
// by copying what remains over it before the source goes, so a rerun after a
// crash never loses either copy. Every other room and every learned skill
// stays untouched, byte for byte. The room list is a directory scan, so a
// moved room simply stops listing and no index names it — a sidekick index
// value is only ever a fresh fusion sidekick, which carries no review or
// build mark. A meta.json that does not parse fails the step, as the
// earlier steps do.
func migrateSkillLoopTakeout(ctx context.Context, storageDir, backupDir string) error {
	root := filepath.Join(storageDir, "conversations")
	entries, err := os.ReadDir(root)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		dir := filepath.Join(root, e.Name())
		raw, err := os.ReadFile(filepath.Join(dir, metaFile))
		if os.IsNotExist(err) {
			continue // no meta — nothing marks it
		}
		if err != nil {
			return err
		}
		var probe struct {
			ReviewOf string          `json:"reviewOf"`
			Build    json.RawMessage `json:"build"`
		}
		if err := json.Unmarshal(raw, &probe); err != nil {
			return fmt.Errorf("conversation %s: meta.json: %w", e.Name(), err)
		}
		build := len(probe.Build) > 0 && string(probe.Build) != "null"
		if probe.ReviewOf == "" && !build {
			continue
		}
		if err := moveAside(dir, filepath.Join(backupDir, "conversations", e.Name())); err != nil {
			return fmt.Errorf("conversation %s: %w", e.Name(), err)
		}
	}

	if err := moveAside(filepath.Join(storageDir, "skill-staging"), filepath.Join(backupDir, "skill-staging")); err != nil {
		return err
	}

	skills := filepath.Join(storageDir, "skills")
	entries, err = os.ReadDir(skills)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if err := moveAside(filepath.Join(skills, e.Name()), filepath.Join(backupDir, "skills", e.Name())); err != nil {
			return err
		}
	}

	return moveAside(filepath.Join(storageDir, storedSkillResetQuarantine),
		filepath.Join(backupDir, storedSkillResetQuarantine))
}

// removeNonDir deletes path when it exists and is not a directory, so a
// partial copy's file or symlink can be rewritten. A directory is left for
// the writer to fail on — replacing a tree is never this helper's call.
func removeNonDir(path string) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.IsDir() {
		return nil
	}
	return os.Remove(path)
}

// moveAside renames src to dst — the backup and the removal in one step. A
// missing src is already done. A dst that exists means an earlier attempt
// moved part of it: the rest is copied over before src goes, so neither
// copy loses bytes. A rename that fails — the backup on another filesystem
// is the expected case — falls back to copy-then-remove.
func moveAside(src, dst string) error {
	if _, err := os.Lstat(src); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if _, err := os.Lstat(dst); err == nil {
		if err := copyDirAll(src, dst); err != nil {
			return err
		}
		return removeTreeWritable(src)
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	if err := copyDirAll(src, dst); err != nil {
		return err
	}
	return removeTreeWritable(src)
}

// removeTreeWritable deletes a tree that may hold read-only directories
// (0555): unlink needs write on the parent, so every directory is granted
// owner rwx before RemoveAll runs. The tree is being deleted either way.
func removeTreeWritable(root string) error {
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Mode().Perm()&0o700 != 0o700 {
			return os.Chmod(path, info.Mode().Perm()|0o700)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return os.RemoveAll(root)
}

// copyDirAll copies a tree for the cross-filesystem fallback: directories
// keep their shape, regular files their bytes, and symlinks stay links —
// a backup must not follow one somewhere the live tree never pointed.
func copyDirAll(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			// Owner bits are added so a read-only source mode (0555) can
			// still be filled; the copy is a backup, not the original.
			return os.MkdirAll(to, info.Mode().Perm()|0o700)
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
				return err
			}
			// A rerun after a crash can find the link already there.
			if err := removeNonDir(to); err != nil {
				return err
			}
			return os.Symlink(target, to)
		case info.Mode().IsRegular():
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
				return err
			}
			// A partial copy can hold a read-only file (0444) that
			// WriteFile could not reopen.
			if err := removeNonDir(to); err != nil {
				return err
			}
			return os.WriteFile(to, raw, info.Mode().Perm())
		default:
			return fmt.Errorf("skill_loop_takeout: %s is not a regular file, directory, or symlink", path)
		}
	})
}

// watchRoomLabel is the handle the heartbeat watch room carries.
const watchRoomLabel = "nusaboss-heartbeat"

// migrateWatchRoomLabel renames a heartbeat watch room that a released
// version named after an animal. A name the owner chose, or a cleared one,
// stays; a handle another room holds is numbered, as a new room's is.
func migrateWatchRoomLabel(ctx context.Context, storageDir, backupDir string) error {
	r := &ConversationRepository{path: filepath.Join(storageDir, "conversations")}
	entries, err := os.ReadDir(r.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		path := filepath.Join(r.path, e.Name(), metaFile)
		raw, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		pairs, err := metaObjectPairs(raw)
		if err != nil {
			return fmt.Errorf("conversation %s: meta.json: %w", e.Name(), err)
		}
		labelAt, label, watchOf := -1, "", ""
		for i, p := range pairs {
			switch p.key {
			case "label":
				labelAt, label = i, steerRawString(p.val)
			case "watchOf":
				watchOf = steerRawString(p.val)
			}
		}
		if watchOf == "" || !valueobject.AnimalLabel(label) {
			continue
		}
		held, err := r.labelsInUseLocked(e.Name())
		if err != nil {
			return err
		}
		used := make(map[string]bool, len(held))
		for l := range held {
			used[l] = true
		}
		next := valueobject.UniqueLabel(watchRoomLabel, used)
		if pairs[labelAt].val, err = json.Marshal(next); err != nil {
			return err
		}
		var b strings.Builder
		b.WriteByte('{')
		for i, p := range pairs {
			if i > 0 {
				b.WriteByte(',')
			}
			key, err := json.Marshal(p.key)
			if err != nil {
				return err
			}
			b.Write(key)
			b.WriteByte(':')
			b.Write(p.val)
		}
		b.WriteByte('}')
		if err := backupMigrationFile(backupDir, e.Name(), path); err != nil {
			return err
		}
		if err := writeFileAtomic(path, []byte(b.String()), 0o600); err != nil {
			return err
		}
		slog.Info("file migration watch_room_label", "conversation", e.Name(), "from", label, "to", next)
	}
	return nil
}

// migrateCompletionHoldFromFailure gives a released failed room its
// completion hold: a record whose stored terminal is failed behind a public
// 4xx/5xx failure held nothing in the version that wrote it, and without the
// field the upgraded wake path would spend the finishes that failure had
// parked. A room whose failure was later overwritten by a completed turn has
// no failure left to derive from and is left as it is; a record already
// carrying completionHold is skipped, so a rerun changes nothing.
func migrateCompletionHoldFromFailure(ctx context.Context, storageDir, backupDir string) error {
	r := &ConversationRepository{path: filepath.Join(storageDir, "conversations")}
	entries, err := os.ReadDir(r.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		path := filepath.Join(r.path, e.Name(), metaFile)
		raw, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		pairs, err := metaObjectPairs(raw)
		if err != nil {
			return fmt.Errorf("conversation %s: meta.json: %w", e.Name(), err)
		}
		terminal, status := "", 0
		held := false
		for _, p := range pairs {
			switch p.key {
			case "terminal":
				terminal = steerRawString(p.val)
			case "failure":
				var failure struct {
					Status int `json:"status"`
				}
				_ = json.Unmarshal(p.val, &failure)
				status = failure.Status
			case "completionHold":
				held = true
			}
		}
		if held || terminal != "failed" || status < 400 || status > 599 {
			continue
		}
		pairs = append(pairs, metaKV{key: "completionHold", val: json.RawMessage("true")})
		var b strings.Builder
		b.WriteByte('{')
		for i, p := range pairs {
			if i > 0 {
				b.WriteByte(',')
			}
			key, err := json.Marshal(p.key)
			if err != nil {
				return err
			}
			b.Write(key)
			b.WriteByte(':')
			b.Write(p.val)
		}
		b.WriteByte('}')
		if err := backupMigrationFile(backupDir, e.Name(), path); err != nil {
			return err
		}
		if err := writeFileAtomic(path, []byte(b.String()), 0o600); err != nil {
			return err
		}
		slog.Info("file migration completion_hold_from_failure", "conversation", e.Name())
	}
	return nil
}

// migrateSystemHeadTakeout removes what released versions stored of the system
// prompt from every room's meta.json: the committed head, the section texts
// the model was told, and the tool list. Nothing takes their place, because the
// harness builds all three when the room's next turn runs (ADR-0032). A record
// that cannot be read is logged and left: nobody reads these members any more,
// so it must not keep the other rooms from starting.
func migrateSystemHeadTakeout(ctx context.Context, storageDir, backupDir string) error {
	root := filepath.Join(storageDir, "conversations")
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	rooms, freed := 0, 0
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		path := filepath.Join(root, e.Name(), metaFile)
		raw, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		pairs, err := metaObjectPairs(raw)
		if err != nil {
			slog.Warn("file migration system_head_takeout left a damaged record", "conversation", e.Name(), "error", err)
			continue
		}
		kept := slices.DeleteFunc(slices.Clone(pairs), func(p metaKV) bool {
			return p.key == "head" || p.key == "announced" || p.key == "tools"
		})
		if len(kept) == len(pairs) {
			continue
		}
		var b strings.Builder
		b.WriteByte('{')
		for i, p := range kept {
			if i > 0 {
				b.WriteByte(',')
			}
			key, err := json.Marshal(p.key)
			if err != nil {
				return err
			}
			b.Write(key)
			b.WriteByte(':')
			b.Write(p.val)
		}
		b.WriteByte('}')
		if err := backupMigrationFile(backupDir, e.Name(), path); err != nil {
			return err
		}
		if err := writeFileAtomic(path, []byte(b.String()), 0o600); err != nil {
			return err
		}
		rooms++
		freed += len(raw) - b.Len()
	}
	slog.Info("file migration system_head_takeout", "conversations", rooms, "bytes", freed)
	return nil
}
