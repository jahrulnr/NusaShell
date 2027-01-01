// Package fs is the Files pane's boundary — the workspace picker's
// directory browse (with opt-in workspace files), the pane's paged listing, and
// its file actions: create, rename, copy, move, trash, delete, upload,
// and the bounded text read/write. Text contents and uploaded bytes do
// cross this boundary; the rules — protection, collisions, conflicts,
// the digest check — live in application/filemanager. Navigation
// ascends to the filesystem root so targets outside home stay
// reachable; every action path must be absolute.
package fs

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/jahrulnr/nusashell/application/filemanager"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// maxEntries bounds one browse listing — picker feeds stay small.
const maxEntries = 1000

type browseDTO struct {
	Path      string     `json:"path"`
	Parent    string     `json:"parent,omitempty"`
	Roots     []rootDTO  `json:"roots"`
	Entries   []entryDTO `json:"entries"`
	Truncated bool       `json:"truncated,omitempty"`
}

type rootDTO struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type entryDTO struct {
	Name          string `json:"name"`
	Path          string `json:"path"`
	Hidden        bool   `json:"hidden,omitempty"`
	WorkspaceFile bool   `json:"workspaceFile,omitempty"`
}

type fileEntryDTO struct {
	Name       string     `json:"name"`
	Path       string     `json:"path"`
	Kind       string     `json:"kind"`
	Size       *int64     `json:"size,omitempty"`
	ModifiedAt *time.Time `json:"modifiedAt,omitempty"`
	Hidden     bool       `json:"hidden,omitempty"`
}

type fileListingDTO struct {
	Path    string         `json:"path"`
	Parent  string         `json:"parent,omitempty"`
	Roots   []rootDTO      `json:"roots"`
	Entries []fileEntryDTO `json:"entries"`
	Total   int            `json:"total"`
	Offset  int            `json:"offset"`
	Limit   int            `json:"limit"`
	HasMore bool           `json:"hasMore"`
}

type fileFailureDTO struct {
	Path   string `json:"path"`
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

type fileResultDTO struct {
	Done   []fileEntryDTO  `json:"done"`
	Failed *fileFailureDTO `json:"failed,omitempty"`
}

type textFileDTO struct {
	Path   string `json:"path"`
	Text   string `json:"text"`
	Digest string `json:"digest"`
}

type workspaceProjectDTO struct {
	Name                 *string `json:"name,omitempty"`
	Instructions         *string `json:"instructions,omitempty"`
	Pinned               *bool   `json:"pinned,omitempty"`
	MemoryGlobalEnabled  *bool   `json:"memoryGlobalEnabled,omitempty"`
	MemoryProjectEnabled *bool   `json:"memoryProjectEnabled,omitempty"`
	LocalModelsOnly      *bool   `json:"localModelsOnly,omitempty"`
}

type codeWorkspaceDTO struct {
	Folders   []string             `json:"folders"`
	Nusashell *workspaceProjectDTO `json:"nusashell,omitempty"`
	Skipped   []string             `json:"skipped,omitempty"`
}

// ConsentService is the application use case behind the meaning-consent
// endpoints; nil leaves them unregistered.
type ConsentService interface {
	Consent(ctx context.Context, root string) (path string, enabled bool, err error)
	SetConsent(ctx context.Context, root string, enabled bool) (path string, enabledOut bool, err error)
}

type consentDTO struct {
	Path    string `json:"path"`
	Enabled bool   `json:"enabled"`
}

// Inside answers the files of a container: the actions on them and its tree.
type Inside func(ctx context.Context, containerID string) (*filemanager.App, drepo.FileTree, error)

// Register mounts this boundary's routes under /api. The pane's routes take
// a container in the query and work in it instead of on this computer. files nil leaves
// the action routes unmounted — browse and consent still answer.
func Register(api *gin.RouterGroup, tree drepo.FileTree, files *filemanager.App, inside Inside, consent ConsentService) {
	// on picks the machine: this one, or the container the query names.
	on := func(h func(*gin.Context, *filemanager.App, drepo.FileTree)) gin.HandlerFunc {
		return func(c *gin.Context) {
			id := c.Query("container")
			if id == "" {
				h(c, files, tree)
				return
			}
			if inside == nil || valueobject.ValidID(id) != nil {
				transport.WriteProblem(c, 404, "not_found", "no such container")
				return
			}
			app, its, err := inside(c.Request.Context(), id)
			if err != nil {
				transport.RespondError(c, err)
				return
			}
			h(c, app, its)
		}
	}
	api.GET("/fs/browse", func(c *gin.Context) { browse(c, tree) })
	if files != nil {
		api.GET("/fs/list", on(listPage))
		api.POST("/fs/entries", on(createEntry))
		api.POST("/fs/rename", on(renameEntry))
		api.POST("/fs/transfer", on(transferEntries))
		api.POST("/fs/delete", on(deleteEntries))
		api.PUT("/fs/upload", on(uploadEntry))
		api.GET("/fs/text", on(readText))
		api.PUT("/fs/text", on(writeText))
		api.GET("/fs/code-workspace", func(c *gin.Context) { readCodeWorkspace(c, files) })
		api.PUT("/fs/code-workspace", func(c *gin.Context) { writeCodeWorkspace(c, files) })
	}
	if consent != nil {
		api.GET("/fs/meaning-consent", func(c *gin.Context) { getConsent(c, consent) })
		api.PUT("/fs/meaning-consent", func(c *gin.Context) { putConsent(c, consent) })
	}
}

// getConsent answers the folder's meaning-search consent.
func getConsent(c *gin.Context, consent ConsentService) {
	path, enabled, err := consent.Consent(c.Request.Context(), c.Query("path"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, consentDTO{Path: path, Enabled: enabled})
}

// putConsent writes the folder's meaning-search consent.
func putConsent(c *gin.Context, consent ConsentService) {
	var in consentDTO
	if err := json.NewDecoder(c.Request.Body).Decode(&in); err != nil {
		transport.WriteProblem(c, 400, "invalid_argument", "body must be {\"path\",\"enabled\"}")
		return
	}
	path, enabled, err := consent.SetConsent(c.Request.Context(), in.Path, in.Enabled)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, consentDTO{Path: path, Enabled: enabled})
}

// respond renders an application error — except the file actions'
// access_denied, which the shared classifier would fold into a 502
// upstream_error meant for dead provider credentials. A local OS
// refusal is a real 403 here.
func respond(c *gin.Context, err error) {
	if ae := apperror.As(err); ae.StatusCode() == http.StatusForbidden {
		code := ae.Code()
		if code == "" {
			code = "access_denied"
		}
		transport.WriteProblem(c, http.StatusForbidden, code, ae.Error())
		return
	}
	transport.RespondError(c, err)
}

// listPage answers one page of a directory for the Files pane.
func listPage(c *gin.Context, files *filemanager.App, tree drepo.FileTree) {
	offset, limit, ok := transport.ParsePageParams(c, 500, 1000)
	if !ok {
		return
	}
	l, err := files.List(c.Request.Context(), c.Query("path"), c.Query("q"),
		c.Query("hidden") == "1", offset, limit)
	if err != nil {
		// The listing shares browse's path rules and its documented 403:
		// forbidden_origin, not the actions' access_denied.
		if ae := apperror.As(err); ae.StatusCode() == http.StatusForbidden {
			transport.WriteProblem(c, http.StatusForbidden, "forbidden_origin", ae.Error())
			return
		}
		respond(c, err)
		return
	}
	out := fileListingDTO{
		Path: l.Path, Parent: l.Parent, Roots: roots(tree, c.Query("container") != ""),
		Entries: make([]fileEntryDTO, 0, len(l.Entries)),
		Total:   l.Total, Offset: l.Offset, Limit: l.Limit, HasMore: l.HasMore,
	}
	for _, e := range l.Entries {
		out.Entries = append(out.Entries, entryJSON(e))
	}
	c.JSON(http.StatusOK, out)
}

// createEntry makes an empty folder or file.
func createEntry(c *gin.Context, files *filemanager.App, _ drepo.FileTree) {
	var in struct {
		Dir  string `json:"dir"`
		Name string `json:"name"`
		Kind string `json:"kind"`
	}
	if !transport.DecodeJSON(c, &in) {
		return
	}
	e, err := files.Create(c.Request.Context(), in.Dir, in.Name, in.Kind)
	if err != nil {
		respond(c, err)
		return
	}
	c.JSON(http.StatusCreated, entryJSON(e))
}

// renameEntry renames a file or folder in place.
func renameEntry(c *gin.Context, files *filemanager.App, _ drepo.FileTree) {
	var in struct {
		Path string `json:"path"`
		Name string `json:"name"`
	}
	if !transport.DecodeJSON(c, &in) {
		return
	}
	e, err := files.Rename(c.Request.Context(), in.Path, in.Name)
	if err != nil {
		respond(c, err)
		return
	}
	c.JSON(http.StatusOK, entryJSON(e))
}

// transferEntries copies or moves entries into a folder.
func transferEntries(c *gin.Context, files *filemanager.App, _ drepo.FileTree) {
	var in struct {
		Action     string   `json:"action"`
		Paths      []string `json:"paths"`
		Dir        string   `json:"dir"`
		OnConflict string   `json:"onConflict"`
	}
	if !transport.DecodeJSON(c, &in) {
		return
	}
	res, err := files.Transfer(c.Request.Context(), in.Action, in.Paths, in.Dir, in.OnConflict)
	if err != nil {
		respond(c, err)
		return
	}
	c.JSON(http.StatusOK, resultJSON(res))
}

// deleteEntries trashes entries — or removes them for good.
func deleteEntries(c *gin.Context, files *filemanager.App, _ drepo.FileTree) {
	var in struct {
		Paths     []string `json:"paths"`
		Permanent bool     `json:"permanent"`
	}
	if !transport.DecodeJSON(c, &in) {
		return
	}
	res, err := files.Delete(c.Request.Context(), in.Paths, in.Permanent)
	if err != nil {
		respond(c, err)
		return
	}
	c.JSON(http.StatusOK, resultJSON(res))
}

// uploadEntry stores the raw body as a file — the name collision is
// answered before the body is read.
func uploadEntry(c *gin.Context, files *filemanager.App, _ drepo.FileTree) {
	e, err := files.Upload(c.Request.Context(), c.Query("dir"), c.Query("name"),
		c.Query("onConflict"), c.Request.Body)
	if err != nil {
		respond(c, err)
		return
	}
	c.JSON(http.StatusCreated, entryJSON(e))
}

// readText returns a text file for editing.
func readText(c *gin.Context, files *filemanager.App, _ drepo.FileTree) {
	t, err := files.ReadText(c.Request.Context(), c.Query("path"))
	if err != nil {
		respond(c, err)
		return
	}
	c.JSON(http.StatusOK, textFileDTO{Path: t.Path, Text: t.Text, Digest: t.Digest})
}

// writeText saves a text file when its digest still matches.
func writeText(c *gin.Context, files *filemanager.App, _ drepo.FileTree) {
	var in struct {
		Path   string `json:"path"`
		Text   string `json:"text"`
		Digest string `json:"digest"`
	}
	if !transport.DecodeJSONLimit(c, &in, transport.TextBodyLimit, "request body exceeds 8 MiB") {
		return
	}
	t, err := files.WriteText(c.Request.Context(), in.Path, in.Text, in.Digest)
	if err != nil {
		respond(c, err)
		return
	}
	c.JSON(http.StatusOK, textFileDTO{Path: t.Path, Text: t.Text, Digest: t.Digest})
}

func workspaceProjectOut(p valueobject.WorkspaceProject) *workspaceProjectDTO {
	out := &workspaceProjectDTO{
		Name: p.Name, Instructions: p.Instructions, Pinned: p.Pinned,
		MemoryGlobalEnabled: p.MemoryGlobalEnabled, MemoryProjectEnabled: p.MemoryProjectEnabled,
		LocalModelsOnly: p.LocalModelsOnly,
	}
	if out.Name == nil && out.Instructions == nil && out.Pinned == nil && out.MemoryGlobalEnabled == nil && out.MemoryProjectEnabled == nil && out.LocalModelsOnly == nil {
		return nil
	}
	return out
}

func workspaceProjectIn(p *workspaceProjectDTO) valueobject.WorkspaceProject {
	if p == nil {
		return valueobject.WorkspaceProject{}
	}
	return valueobject.WorkspaceProject{
		Name: p.Name, Instructions: p.Instructions, Pinned: p.Pinned,
		MemoryGlobalEnabled: p.MemoryGlobalEnabled, MemoryProjectEnabled: p.MemoryProjectEnabled,
		LocalModelsOnly: p.LocalModelsOnly,
	}
}

// readCodeWorkspace resolves the workspace file's local roots for the
// project picker.
func readCodeWorkspace(c *gin.Context, files *filemanager.App) {
	out, err := files.ReadCodeWorkspace(c.Request.Context(), c.Query("path"))
	if err != nil {
		respond(c, err)
		return
	}
	c.JSON(http.StatusOK, codeWorkspaceDTO{Folders: out.Folders, Nusashell: workspaceProjectOut(out.Project), Skipped: out.Skipped})
}

// writeCodeWorkspace creates or digest-replaces one workspace file without
// touching the project record.
func writeCodeWorkspace(c *gin.Context, files *filemanager.App) {
	var in struct {
		Dir       string               `json:"dir"`
		Name      string               `json:"name"`
		Folders   []string             `json:"folders"`
		Nusashell *workspaceProjectDTO `json:"nusashell"`
		Digest    string               `json:"digest,omitempty"`
	}
	if !transport.DecodeJSONLimit(c, &in, transport.TextBodyLimit, "request body exceeds 8 MiB") {
		return
	}
	if in.Nusashell == nil {
		transport.WriteProblem(c, 400, "invalid_argument", "nusashell is required")
		return
	}
	path, err := files.WriteCodeWorkspace(c.Request.Context(), filemanager.CodeWorkspaceSave{
		Dir: in.Dir, Name: in.Name, Folders: in.Folders,
		Project: workspaceProjectIn(in.Nusashell), Digest: in.Digest,
	})
	if err != nil {
		respond(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"path": path})
}

func entryJSON(e filemanager.Entry) fileEntryDTO {
	return fileEntryDTO{
		Name: e.Name, Path: e.Path, Kind: string(e.Kind),
		Size: e.Size, ModifiedAt: e.ModifiedAt, Hidden: e.Hidden,
	}
}

func resultJSON(r filemanager.Result) fileResultDTO {
	out := fileResultDTO{Done: make([]fileEntryDTO, 0, len(r.Done))}
	for _, e := range r.Done {
		out.Done = append(out.Done, entryJSON(e))
	}
	if r.Failed != nil {
		out.Failed = &fileFailureDTO{Path: r.Failed.Path, Code: r.Failed.Code, Detail: r.Failed.Detail}
	}
	return out
}

func browse(c *gin.Context, tree drepo.FileTree) {
	workspaceFiles := c.Query("workspaceFiles")
	if workspaceFiles != "" && workspaceFiles != "true" {
		transport.WriteProblem(c, 400, "invalid_argument", "workspaceFiles must be true when present")
		return
	}
	includeWorkspaceFiles := workspaceFiles == "true"
	dir := strings.TrimSpace(c.Query("path"))
	if dir == "" {
		home, err := tree.HomeDir()
		if err != nil {
			transport.WriteProblem(c, 500, "internal", "could not resolve the home directory")
			return
		}
		dir = home
	}
	if !filepath.IsAbs(dir) {
		transport.WriteProblem(c, 400, "invalid_argument", "path must be absolute")
		return
	}
	dir = filepath.Clean(dir)
	info, err := tree.Stat(dir)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			transport.WriteProblem(c, 403, "forbidden_origin", "directory is not readable")
			return
		}
		transport.WriteProblem(c, 404, "not_found", "no such directory")
		return
	}
	if !info.IsDir() {
		transport.WriteProblem(c, 404, "not_found", "no such directory")
		return
	}
	ents, err := tree.ReadDir(dir)
	if err != nil {
		// The contract's closed code set has no separate "unreadable
		// directory" member; 403's catalog code is forbidden_origin.
		transport.WriteProblem(c, 403, "forbidden_origin", "directory is not readable")
		return
	}
	out := browseDTO{Path: dir, Roots: roots(tree, false), Entries: make([]entryDTO, 0)}
	if parent := filepath.Dir(dir); parent != dir {
		out.Parent = parent
	}
	truncated := false
	for _, e := range ents {
		isDir := e.IsDir()
		workspaceFile := false
		if e.Type()&os.ModeSymlink != 0 {
			// A link counts only when it resolves to a directory or, in the
			// project picker's opt-in listing, a regular workspace file.
			fi, err := tree.Stat(filepath.Join(dir, e.Name()))
			if err != nil {
				continue
			}
			isDir = fi.IsDir()
			workspaceFile = includeWorkspaceFiles && !isDir && fi.Mode().IsRegular() && strings.HasSuffix(strings.ToLower(e.Name()), ".code-workspace")
		} else if !isDir {
			workspaceFile = includeWorkspaceFiles && e.Type().IsRegular() && strings.HasSuffix(strings.ToLower(e.Name()), ".code-workspace")
		}
		if !isDir && !workspaceFile {
			continue
		}
		if len(out.Entries) >= maxEntries {
			truncated = true
			break
		}
		out.Entries = append(out.Entries, entryDTO{
			Name:          e.Name(),
			Path:          filepath.Join(dir, e.Name()),
			Hidden:        strings.HasPrefix(e.Name(), "."),
			WorkspaceFile: workspaceFile,
		})
	}
	out.Truncated = truncated
	sort.Slice(out.Entries, func(i, j int) bool {
		if out.Entries[i].WorkspaceFile != out.Entries[j].WorkspaceFile {
			return !out.Entries[i].WorkspaceFile
		}
		return out.Entries[i].Name < out.Entries[j].Name
	})
	c.JSON(http.StatusOK, out)
}

// roots lists the navigable filesystem roots — "/" on unix, the present
// drive letters on Windows — so the picker can jump to a tree outside
// the current directory's ancestry.
func roots(tree drepo.FileTree, container bool) []rootDTO {
	if container || runtime.GOOS != "windows" {
		return []rootDTO{{Name: "/", Path: "/"}}
	}
	var out []rootDTO
	for d := 'A'; d <= 'Z'; d++ {
		p := string(d) + `:\`
		if _, err := tree.Stat(p); err == nil {
			out = append(out, rootDTO{Name: string(d) + ":", Path: p})
		}
	}
	return out
}
