// Package clawhubtest is a small ClawHub for tests: the public read endpoints
// NusaShell uses, answering in the shapes of openclaw/clawhub's docs/http-api.md
// and its handlers.
package clawhubtest

import (
	"archive/zip"
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Release is one published version. Status is the scan's word ("clean",
// "suspicious", "malicious", "pending"), and Withheld makes the registry refuse
// its download.
type Release struct {
	Version  string
	Files    map[string]string
	Status   string
	Overview string
	Withheld bool
}

// Item is one plugin or skill. Family is "bundle-plugin", "code-plugin", or
// "skill"; Releases are oldest first. A skill without one is only a link to
// GitHub.
type Item struct {
	Family    string
	Owner     string
	Name      string
	Unscoped  bool
	Title     string
	Summary   string
	Category  string
	Official  bool
	Downloads int
	OS        []string
	Releases  []Release
}

// Hub answers as ClawHub. Change it under Update while it serves.
type Hub struct {
	mu    sync.Mutex
	Items []Item
	// Tamper swaps the bytes of every file in a download.
	Tamper bool
	// Busy makes every answer a 429 with this Retry-After.
	Busy int
	// Asked counts the requests by path.
	Asked map[string]int
}

func (h *Hub) Update(change func(*Hub)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	change(h)
}

// Count is how often the paths that start with prefix were asked.
func (h *Hub) Count(prefix string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for path, times := range h.Asked {
		if strings.HasPrefix(path, prefix) {
			n += times
		}
	}
	return n
}

func (i Item) packageName() string {
	if i.Unscoped {
		return i.Name
	}
	return "@" + i.Owner + "/" + i.Name
}

func (i Item) latest() *Release {
	if len(i.Releases) == 0 {
		return nil
	}
	return &i.Releases[len(i.Releases)-1]
}

func (i Item) release(version string) *Release {
	if version == "" {
		return i.latest()
	}
	for n := range i.Releases {
		if i.Releases[n].Version == version {
			return &i.Releases[n]
		}
	}
	return nil
}

func (i Item) row() map[string]any {
	version := any(nil)
	if latest := i.latest(); latest != nil {
		version = latest.Version
	}
	channel := "community"
	if i.Official {
		channel = "official"
	}
	return map[string]any{"name": i.packageName(), "displayName": i.Title, "family": i.Family, "channel": channel, "isOfficial": i.Official,
		"summary": i.Summary, "ownerHandle": i.Owner, "createdAt": 1, "updatedAt": 2, "latestVersion": version, "categories": []string{i.Category},
		"topics": []string{}, "capabilities": []string{}, "stats": map[string]any{"downloads": i.Downloads, "installs": 0, "stars": 0, "versions": len(i.Releases)}}
}

func (r Release) files() []map[string]any {
	out := []map[string]any{}
	for _, name := range slices.Sorted(maps.Keys(r.Files)) {
		sum := sha256.Sum256([]byte(r.Files[name]))
		out = append(out, map[string]any{"path": name, "size": len(r.Files[name]), "sha256": hex.EncodeToString(sum[:]), "contentType": "text/plain"})
	}
	return out
}

func (i Item) security(r Release) map[string]any {
	verdict := r.Status
	if verdict == "suspicious" {
		verdict = "review"
	}
	return map[string]any{"overview": r.Overview, "verdict": verdict,
		"securityAuditUrl": "https://clawhub.ai/" + i.Owner + "/plugins/" + i.Name + "/security-audit?version=" + r.Version,
		"package":          map[string]any{"name": i.packageName(), "displayName": i.Title, "family": i.Family},
		"release":          map[string]any{"releaseId": "packageReleases:1", "version": r.Version, "createdAt": 1},
		"trust": map[string]any{"scanStatus": r.Status, "moderationState": nil, "blockedFromDownload": r.Withheld || r.Status == "malicious",
			"reasons": []string{}, "pending": r.Status == "pending", "stale": false}}
}

func (h *Hub) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.Asked == nil {
		h.Asked = map[string]int{}
	}
	path := strings.TrimPrefix(req.URL.Path, "/api/v1/")
	h.Asked[path]++
	if h.Busy > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(h.Busy))
		refuse(w, http.StatusTooManyRequests, "Rate limit exceeded")
		return
	}
	query := req.URL.Query()
	switch {
	case path == "plugins/categories":
		reply(w, map[string]any{"categories": []map[string]any{{"slug": "developer-tools", "label": "Developer tools", "description": "", "icon": "code", "order": 1}, {"slug": "productivity", "label": "Productivity", "description": "", "icon": "check", "order": 2}}})
	case path == "skills/-/categories":
		reply(w, map[string]any{"categories": []map[string]any{{"slug": "research", "label": "Research", "description": "", "icon": "search"}, {"slug": "productivity", "label": "Productivity", "description": "", "icon": "check"}}})
	case path == "plugins" || path == "bundle-plugins":
		h.list(w, query.Get, func(i Item) bool {
			return i.Family == "bundle-plugin" || path == "plugins" && i.Family == "code-plugin"
		}, Item.row)
	case path == "plugins/search":
		results := []map[string]any{}
		for _, i := range h.Items {
			if i.Family != "skill" && i.matches(query.Get("q"), query.Get("category")) {
				results = append(results, map[string]any{"score": 1, "package": i.row()})
			}
		}
		reply(w, map[string]any{"results": results, "connections": []any{}})
	case path == "skills":
		h.list(w, query.Get, func(i Item) bool { return i.Family == "skill" }, func(i Item) map[string]any {
			row := map[string]any{"ownerHandle": i.Owner, "slug": i.Name, "displayName": i.Title, "summary": i.Summary, "categories": []string{i.Category},
				"stats": map[string]any{"downloads": i.Downloads}, "latestVersion": nil, "metadata": nil}
			if latest := i.latest(); latest != nil {
				row["latestVersion"] = map[string]any{"version": latest.Version, "createdAt": 1, "changelog": "", "license": nil}
			}
			if i.OS != nil {
				row["metadata"] = map[string]any{"os": i.OS, "systems": nil}
			}
			return row
		})
	case path == "search":
		results := []map[string]any{{"id": "skills-sh:other/skills/mirror", "source": "skills-sh", "slug": "mirror", "displayName": "Mirror", "summary": nil, "ownerHandle": "other", "version": nil, "downloads": 9}}
		for _, i := range h.Items {
			if i.Family == "skill" && i.matches(query.Get("q"), query.Get("category")) {
				row := map[string]any{"source": "clawhub", "slug": i.Name, "displayName": i.Title, "summary": i.Summary, "ownerHandle": i.Owner, "official": i.Official, "categories": []string{i.Category}, "version": nil, "downloads": i.Downloads}
				if latest := i.latest(); latest != nil {
					row["version"] = latest.Version
				}
				results = append(results, row)
			}
		}
		reply(w, map[string]any{"results": results})
	case path == "skills/-/security-verdicts" && req.Method == http.MethodPost:
		h.verdicts(w, req)
	case path == "download":
		i := h.find("skill", query.Get("ownerHandle"), query.Get("slug"))
		if i == nil || i.release(query.Get("version")) == nil {
			refuse(w, http.StatusNotFound, "Version not found")
			return
		}
		h.download(w, *i.release(query.Get("version")), "", map[string]string{"_meta.json": `{"ownerId":"1","slug":"` + i.Name + `"}`})
	case strings.HasPrefix(path, "skills/"):
		h.skill(w, strings.Split(strings.TrimPrefix(path, "skills/"), "/"), query.Get("ownerHandle"))
	case strings.HasPrefix(path, "packages/"):
		h.packages(w, strings.Split(strings.TrimPrefix(path, "packages/"), "/"), query.Get)
	default:
		refuse(w, http.StatusNotFound, "Not found")
	}
}

func (i Item) matches(text, category string) bool {
	return (category == "" || category == i.Category) && strings.Contains(strings.ToLower(i.Name+" "+i.Title+" "+i.Summary), strings.ToLower(text))
}

func (h *Hub) list(w http.ResponseWriter, query func(string) string, want func(Item) bool, row func(Item) map[string]any) {
	rows := []map[string]any{}
	for _, i := range h.Items {
		if want(i) && i.matches("", query("category")) {
			rows = append(rows, row(i))
		}
	}
	limit, _ := strconv.Atoi(query("limit"))
	from, _ := strconv.Atoi(strings.TrimPrefix(query("cursor"), "c"))
	to := min(len(rows), from+cmp.Or(limit, 25))
	next := any(nil)
	if to < len(rows) {
		next = fmt.Sprintf("c%d", to)
	}
	reply(w, map[string]any{"items": rows[from:to], "nextCursor": next})
}

// find takes a package name as the registry does: with its scope, or the
// publisher before an unscoped one.
func (h *Hub) find(family, owner, name string) *Item {
	for n := range h.Items {
		if i := &h.Items[n]; (i.Family == "skill") == (family == "skill") && i.Name == name && i.Owner == owner {
			return i
		}
	}
	return nil
}

func (h *Hub) verdicts(w http.ResponseWriter, req *http.Request) {
	var body struct {
		Items []struct{ Slug, OwnerHandle, Version string } `json:"items"`
	}
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil || len(body.Items) == 0 || len(body.Items) > 100 {
		refuse(w, http.StatusBadRequest, "items must contain 1 to 100 entries")
		return
	}
	out := []map[string]any{}
	for _, ask := range body.Items {
		row := map[string]any{"requestedSlug": ask.Slug, "requestedOwnerHandle": ask.OwnerHandle, "requestedVersion": ask.Version}
		var release *Release
		i := h.find("skill", ask.OwnerHandle, ask.Slug)
		if i != nil {
			release = i.release(ask.Version)
		}
		if release == nil {
			row["ok"], row["decision"], row["reasons"], row["security"] = false, "fail", []string{"version.not_found"}, nil
		} else {
			row["ok"], row["decision"], row["reasons"] = release.Status == "clean", "pass", []string{}
			if release.Withheld || release.Status == "malicious" {
				row["reasons"] = []string{"moderation.malware_blocked"}
			}
			row["slug"], row["version"], row["overview"] = i.Name, release.Version, release.Overview
			row["securityAuditUrl"] = "https://clawhub.ai/" + i.Owner + "/skills/" + i.Name + "/security-audit?version=" + release.Version
			row["security"] = map[string]any{"status": release.Status, "passed": release.Status == "clean"}
		}
		out = append(out, row)
	}
	reply(w, map[string]any{"schema": "clawhub.skill.security-verdicts.v1", "items": out})
}

func (h *Hub) skill(w http.ResponseWriter, path []string, owner string) {
	i := h.find("skill", owner, path[0])
	if i == nil {
		refuse(w, http.StatusNotFound, "Skill not found")
		return
	}
	if len(path) == 3 && path[1] == "versions" {
		release := i.release(path[2])
		switch {
		case release == nil:
			refuse(w, http.StatusNotFound, "Version not found")
		case release.Withheld || release.Status == "malicious":
			refuse(w, http.StatusForbidden, "Blocked: this skill has been flagged as malicious.")
		default:
			reply(w, map[string]any{"skill": map[string]any{"slug": i.Name, "displayName": i.Title}, "version": map[string]any{"version": release.Version, "files": release.files()}})
		}
		return
	}
	answer := map[string]any{"skill": map[string]any{"slug": i.Name, "displayName": i.Title, "summary": i.Summary, "stats": map[string]any{"downloads": i.Downloads}},
		"latestVersion": nil, "metadata": nil, "owner": map[string]any{"handle": i.Owner, "displayName": nil, "image": nil}, "moderation": nil}
	if latest := i.latest(); latest != nil {
		answer["latestVersion"] = map[string]any{"version": latest.Version}
	}
	if i.OS != nil {
		answer["metadata"] = map[string]any{"os": i.OS, "systems": nil}
	}
	reply(w, answer)
}

func (h *Hub) packages(w http.ResponseWriter, path []string, query func(string) string) {
	var i *Item
	if scope, ok := strings.CutPrefix(path[0], "@"); ok && len(path) > 1 {
		i, path = h.find("plugin", scope, path[1]), path[2:]
	} else {
		for n := range h.Items {
			if h.Items[n].Unscoped && h.Items[n].Name == path[0] {
				i = &h.Items[n]
			}
		}
		path = path[1:]
	}
	if i == nil {
		refuse(w, http.StatusNotFound, "Package not found")
		return
	}
	owner := map[string]any{"handle": i.Owner, "displayName": nil, "image": nil, "official": i.Official}
	what := strings.Join(path, "/")
	version := query("version")
	if len(path) == 3 && path[0] == "versions" {
		what, version = path[2], path[1]
	}
	release := i.release(version)
	if what != "" && release == nil && (version != "" || what != "detail") {
		refuse(w, http.StatusNotFound, "Version not found")
		return
	}
	switch what {
	case "":
		reply(w, map[string]any{"package": i.row(), "owner": owner})
	case "detail":
		answer := map[string]any{"package": i.row(), "owner": owner, "versions": map[string]any{"items": []any{}, "nextCursor": nil}, "version": nil, "readme": nil, "security": nil}
		if release != nil {
			answer["version"] = map[string]any{"version": release.Version, "createdAt": 1, "changelog": "", "files": release.files()}
			answer["security"] = i.security(*release)
		}
		reply(w, answer)
	case "security":
		reply(w, i.security(*release))
	case "file":
		body, ok := release.Files[query("path")]
		if !ok {
			refuse(w, http.StatusNotFound, "File not found")
			return
		}
		_, _ = w.Write([]byte(body))
	case "download":
		if release.Withheld || release.Status == "malicious" {
			refuse(w, http.StatusForbidden, "Blocked: this package release has been flagged as malicious and cannot be downloaded.")
			return
		}
		h.download(w, *release, "package/", nil)
	default:
		refuse(w, http.StatusNotFound, "Not found")
	}
}

func (h *Hub) download(w http.ResponseWriter, release Release, root string, extra map[string]string) {
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	files := maps.Clone(release.Files)
	maps.Copy(files, extra)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		entry, err := zw.Create(root + name)
		if err != nil {
			refuse(w, http.StatusInternalServerError, err.Error())
			return
		}
		body := files[name]
		if h.Tamper {
			body += " "
		}
		_, _ = entry.Write([]byte(body))
	}
	_ = zw.Close()
	w.Header().Set("Content-Type", "application/zip")
	_, _ = w.Write(out.Bytes())
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func refuse(w http.ResponseWriter, status int, text string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(text))
}
