package repoconversation

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// historyDir holds a room's past written for agents to read: see
// application/transcript for what is in it. The store never reads it back.
const historyDir = "history"

// historyStaging prefixes the file a write stages before its rename.
const historyStaging = ".tmp-"

type roomHistory struct{ room, dir string }

// History opens the room's history folder, making it when missing, with the
// same refusal of planted links as the tool-output folder.
func (r *ToolOutputRepository) History(ctx context.Context, conversationID string) (drepo.RoomHistory, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validID(conversationID); err != nil {
		return nil, err
	}
	room := filepath.Join(r.root, conversationID)
	if err := realRoom(room, conversationID); err != nil {
		return nil, err
	}
	dir, err := ownedDir(room, historyDir)
	if err != nil {
		return nil, err
	}
	return roomHistory{room: room, dir: dir}, nil
}

func (h roomHistory) Path() string { return h.dir }

func (h roomHistory) Names() ([]string, error) {
	var names []string
	err := filepath.WalkDir(h.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(h.dir, path)
		if err != nil {
			return err
		}
		names = append(names, filepath.ToSlash(rel))
		return nil
	})
	return names, err
}

// at resolves a name inside the folder.
func (h roomHistory) at(name string) (string, error) {
	local := filepath.FromSlash(name)
	if !filepath.IsLocal(local) {
		return "", fmt.Errorf("history file %q is outside its folder", name)
	}
	return filepath.Join(h.dir, local), nil
}

func (h roomHistory) Read(name string) ([]byte, error) {
	path, err := h.at(name)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

// Write stages the file beside its name and renames it into place, so a link
// planted at the name is replaced rather than followed. It is not synced: a
// file lost to a crash is written again from the conversation.
func (h roomHistory) Write(name string, data []byte) error {
	path, err := h.at(name)
	if err != nil {
		return err
	}
	parent := h.dir
	if sub, _, nested := strings.Cut(name, "/"); nested {
		if parent, err = ownedDir(h.dir, sub); err != nil {
			return err
		}
	}
	f, err := os.CreateTemp(parent, historyStaging+"*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

func (h roomHistory) Remove(name string) error {
	path, err := h.at(name)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (h roomHistory) Kept(path string) string {
	if filepath.Dir(path) != filepath.Join(h.room, toolOutputDir) {
		return ""
	}
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return "../" + toolOutputDir + "/" + filepath.Base(path)
}

// dropHistory removes a room's history folder because the messages it was
// written from changed. What cannot be removed now — another program holds a
// file open — goes when the folder is next written: without its state file it
// is written anew, and what it no longer needs is removed.
func dropHistory(roomDir string) {
	dir := filepath.Join(roomDir, historyDir)
	if err := os.RemoveAll(dir); err != nil {
		slog.Warn("could not remove a thread's history folder", "dir", dir, "err", err)
	}
}
