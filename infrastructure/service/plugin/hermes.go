package serviceplugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/goccy/go-yaml"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// HermesMarketplace is the name Hermes Agent's catalog is stored under; its
// files do not carry one.
const HermesMarketplace = "hermes-agent"

const (
	hermesNative = "Made for Hermes only. It runs inside Hermes Agent itself, so NusaShell cannot start it."
	hermesOAuth  = "It mentions a sign-in through the browser (OAuth). NusaShell cannot do that for a plugin's server yet, so its tools may not connect."
	// hermesChecks is how many entries are looked up at once, and
	// hermesCheckTime how long an add or a refresh waits for all of them.
	hermesChecks    = 24
	hermesCheckTime = 90 * time.Second
)

type hermesEntry struct {
	Name        string   `yaml:"name"`
	Title       string   `yaml:"title"`
	Description string   `yaml:"description"`
	Repo        string   `yaml:"repo"`
	SHA         string   `yaml:"sha"`
	Subdir      string   `yaml:"subdir"`
	Maintainer  string   `yaml:"maintainer"`
	Tier        string   `yaml:"tier"`
	Category    string   `yaml:"category"`
	Version     any      `yaml:"version"`
	DocsURL     string   `yaml:"docs_url"`
	Platforms   []string `yaml:"platforms"`
	KnownIssues any      `yaml:"known_issues"`
}

type hermesRemoved struct {
	Removed []struct {
		Name   string `yaml:"name"`
		Reason string `yaml:"reason"`
		Date   any    `yaml:"date"`
	} `yaml:"removed"`
}

// hermesCatalog reads Hermes Agent's plugin-catalog directory: one YAML file
// per plugin, each pinned to a reviewed commit, and removed.yaml. The catalog
// does not say which plugins are portable packages (Agent Plugins, a
// plugin.json at the package root) and which are Python for Hermes itself, so
// each entry's pinned commit is asked for that one file.
func (f *Fetcher) hermesCatalog(ctx context.Context, dir string, previous []valueobject.PluginMarketplaceEntry) (valueobject.PluginCatalog, bool, error) {
	catalog := valueobject.PluginCatalog{Name: HermesMarketplace}
	body, err := os.ReadFile(filepath.Join(dir, "removed.yaml"))
	if errors.Is(err, fs.ErrNotExist) {
		return catalog, false, nil
	}
	if err != nil {
		return catalog, false, err
	}
	var removed hermesRemoved
	if err := yaml.Unmarshal(body, &removed); err != nil {
		return catalog, false, fmt.Errorf("read removed.yaml: %w", err)
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		return catalog, false, err
	}
	known := make(map[valueobject.PluginSource]valueobject.PluginMarketplaceEntry, len(previous))
	for _, entry := range previous {
		if !entry.Unchecked && entry.Source.Pinned() {
			known[entry.Source] = entry
		}
	}
	listed := map[string]bool{}
	var ask []int
	for _, file := range files {
		if filepath.Base(file) == "removed.yaml" {
			continue
		}
		body, err := os.ReadFile(file)
		if err != nil {
			return catalog, false, err
		}
		var raw hermesEntry
		name := strings.TrimSuffix(filepath.Base(file), ".yaml")
		if err := yaml.Unmarshal(body, &raw); err != nil {
			catalog.Diagnostics = append(catalog.Diagnostics, fmt.Sprintf("marketplace entry %q skipped: %v", name, err))
			continue
		}
		if raw.Name != "" {
			name = strings.TrimSpace(raw.Name)
		}
		entry := hermesListing(name, raw)
		if entry.Installable {
			if was, ok := known[entry.Source]; ok {
				entry.Unchecked, entry.Installable, entry.Reason, entry.Limit = false, was.Installable, was.Reason, was.Limit
			} else {
				ask = append(ask, len(catalog.Entries))
			}
		}
		listed[name] = true
		catalog.Entries = append(catalog.Entries, entry)
	}
	if len(catalog.Entries) == 0 {
		return catalog, false, nil
	}
	f.checkHermes(ctx, catalog.Entries, ask)
	if err := ctx.Err(); err != nil {
		return catalog, false, err
	}
	for _, item := range removed.Removed {
		name := strings.TrimSpace(item.Name)
		if name == "" || listed[name] {
			continue
		}
		reason := strings.TrimSpace(item.Reason)
		if date := strings.TrimSpace(fmt.Sprint(item.Date)); item.Date != nil && date != "" {
			reason = strings.TrimSpace(date + ": " + reason)
		}
		if reason == "" {
			reason = "no reason given"
		}
		catalog.Entries = append(catalog.Entries, valueobject.PluginMarketplaceEntry{Name: name, Removed: reason,
			Reason: "Hermes took this plugin out of its catalog. " + reason})
	}
	return catalog, true, nil
}

// hermesListing is one catalog file as a marketplace entry, before the package
// format is known.
func hermesListing(name string, raw hermesEntry) valueobject.PluginMarketplaceEntry {
	entry := valueobject.PluginMarketplaceEntry{Name: name, Title: strings.TrimSpace(raw.Title), Description: strings.TrimSpace(raw.Description),
		Category: raw.Category, Publisher: raw.Maintainer, Tier: raw.Tier, Notes: hermesNotes(raw.KnownIssues), Unchecked: true}
	if raw.Version != nil {
		entry.Version = strings.TrimSpace(fmt.Sprint(raw.Version))
	}
	for _, link := range []string{raw.DocsURL, raw.Repo} {
		if strings.HasPrefix(link, "https://") {
			entry.Homepage = link
			break
		}
	}
	for _, platform := range raw.Platforms {
		if platform == "macos" {
			platform = "darwin"
		}
		entry.Systems = append(entry.Systems, platform)
	}
	entry.Source = valueobject.PluginSource{Kind: enum.PluginSourceGit, URL: strings.TrimSpace(raw.Repo), SHA: strings.ToLower(strings.TrimSpace(raw.SHA)),
		Subdir: strings.Trim(strings.TrimSpace(raw.Subdir), "/"), Format: enum.PluginFormatAgentPlugins}
	// The catalog's promise is a reviewed commit. Without one there is nothing
	// to install that anybody reviewed.
	if err := entry.Source.Validate(); err != nil {
		entry.Reason, entry.Unchecked = "The catalog entry cannot be read: "+err.Error()+".", false
		return entry
	}
	if !entry.Source.Pinned() {
		entry.Reason, entry.Unchecked = "The catalog names no reviewed commit for it.", false
		return entry
	}
	entry.Installable = true
	return entry
}

// hermesNotes reads the known issues. They are sentences people write in YAML
// without quotes, so one with a colon arrives as a map, and some write one
// sentence where a list belongs.
func hermesNotes(raw any) []string {
	switch v := raw.(type) {
	case nil:
		return nil
	case []any:
		var out []string
		for _, item := range v {
			out = append(out, hermesNotes(item)...)
		}
		return out
	case map[string]any:
		var out []string
		for _, key := range slices.Sorted(maps.Keys(v)) {
			out = append(out, key+": "+strings.Join(hermesNotes(v[key]), " "))
		}
		return out
	}
	if text := strings.TrimSpace(fmt.Sprint(raw)); text != "" {
		return []string{text}
	}
	return nil
}

var oauthWord = regexp.MustCompile(`(?i)\boauth\b`)

// checkHermesEntry asks whether the entry's pinned commit is a portable
// package. The catalog states nowhere that a server wants a browser sign-in, so
// for a description that mentions one the package's servers are read too: a
// program signs in by itself, and a header carries a key instead.
func (f *Fetcher) checkHermesEntry(ctx context.Context, entry *valueobject.PluginMarketplaceEntry) error {
	file, ok := rawFile(entry.Source, "plugin.json")
	if !ok {
		return nil
	}
	_, portable, err := f.ask(ctx, http.MethodHead, file)
	if err != nil {
		return err
	}
	limit := ""
	if portable && oauthWord.MatchString(entry.Description) {
		file, _ = rawFile(entry.Source, "mcp.json")
		body, found, err := f.ask(ctx, http.MethodGet, file)
		if err != nil {
			return err
		}
		if found && signsInRemotely(body) {
			limit = hermesOAuth
		}
	}
	entry.Unchecked, entry.Installable, entry.Limit = false, portable, limit
	if !portable {
		entry.Reason = hermesNative
	}
	return nil
}

func signsInRemotely(body []byte) bool {
	var file struct {
		Servers map[string]struct {
			URL     string         `json:"url"`
			Headers map[string]any `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(body, &file); err != nil {
		return false
	}
	for _, server := range file.Servers {
		if server.URL != "" && len(server.Headers) == 0 {
			return true
		}
	}
	return false
}

// checkHermes looks each entry up at its pinned commit. An entry it gets no
// clear answer for stays unchecked, and a host that asks for a pause ends the
// whole round: the next refresh asks for what is left.
func (f *Fetcher) checkHermes(ctx context.Context, entries []valueobject.PluginMarketplaceEntry, ask []int) {
	ctx, stop := context.WithTimeout(ctx, hermesCheckTime)
	defer stop()
	work := make(chan int)
	var wg sync.WaitGroup
	for range hermesChecks {
		wg.Go(func() {
			for i := range work {
				if err := f.checkHermesEntry(ctx, &entries[i]); errors.Is(err, errSlowDown) {
					stop()
				}
			}
		})
	}
	for _, i := range ask {
		select {
		case work <- i:
			continue
		case <-ctx.Done():
		}
		break
	}
	close(work)
	wg.Wait()
}

// rawFile is the address of one file of a pinned public GitHub source.
func rawFile(src valueobject.PluginSource, name string) (string, bool) {
	u, err := url.Parse(src.URL)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(strings.TrimPrefix(u.Hostname(), "www."), "github.com") {
		return "", false
	}
	owner, repo, ok := strings.Cut(strings.TrimSuffix(strings.Trim(u.Path, "/"), ".git"), "/")
	if !ok || owner == "" || repo == "" || strings.Contains(repo, "/") {
		return "", false
	}
	return (&url.URL{Scheme: "https", Host: "raw.githubusercontent.com", Path: path.Join("/", owner, repo, src.SHA, src.Subdir, name)}).String(), true
}

var errSlowDown = errors.New("the host asks to slow down")

// ask reads one small file, or with HEAD only whether it is there.
func (f *Fetcher) ask(ctx context.Context, method, address string) ([]byte, bool, error) {
	req, err := http.NewRequestWithContext(ctx, method, address, nil)
	if err != nil {
		return nil, false, err
	}
	res, err := f.http.Do(req)
	if err != nil {
		return nil, false, err
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	_ = res.Body.Close()
	switch {
	case res.StatusCode == http.StatusOK:
		return body, err == nil, err
	case res.StatusCode == http.StatusNotFound:
		return nil, false, nil
	case res.StatusCode == http.StatusTooManyRequests, res.StatusCode == http.StatusForbidden:
		return nil, false, errSlowDown
	}
	return nil, false, fmt.Errorf("%s answered %s", address, res.Status)
}
