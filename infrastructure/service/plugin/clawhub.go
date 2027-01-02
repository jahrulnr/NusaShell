package serviceplugin

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/goccy/go-yaml"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/service/archive"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// ClawHub is OpenClaw's registry. Its public API may be used for another
// program's list as long as answers are kept for a while, a request to slow down
// is honoured, and every listing links to its page there
// (docs/api.md in openclaw/clawhub).
const (
	hubPage = 50
	// hubChecks is how many releases of one page are looked up at once, and
	// hubCheckTime how long a page waits for them.
	hubChecks    = 12
	hubCheckTime = 8 * time.Second
	hubAnswer    = 8 << 20
	hubPackage   = 200 << 20
	// How long an answer is kept. An install always asks again.
	hubListTTL     = 5 * time.Minute
	hubScanTTL     = 10 * time.Minute
	hubCategoryTTL = 6 * time.Hour
	hubKept        = 2000
)

const (
	hubNative    = "Made for OpenClaw only. It runs inside OpenClaw itself, so NusaShell cannot start it."
	hubNoRelease = "ClawHub has no published version of it."
	hubOnGitHub  = "ClawHub keeps no copy of this skill, only a link to GitHub, so there is no checked version to install."
)

type hubKeep struct {
	body  []byte
	until time.Time
}

// hub is the client side of ClawHub's API.
type hub struct {
	mu     sync.Mutex
	kept   map[string]hubKeep
	paused time.Time
	// portable remembers which releases hold a plugin.json, by address.
	portable map[string]bool
}

// hubRefused is an answer that is not a 200, in the registry's own words.
type hubRefused struct {
	status int
	text   string
}

func (e *hubRefused) Error() string { return fmt.Sprintf("ClawHub answered %d: %s", e.status, e.text) }

// hubError words a failure for the owner.
func hubError(err error) error {
	if _, ok := errors.AsType[apperror.IAppError](err); ok {
		return err
	}
	if refused, ok := errors.AsType[*hubRefused](err); ok {
		if refused.status == http.StatusNotFound {
			return apperror.New(apperror.StatusNotFound, "ClawHub does not know this package", err)
		}
		return apperror.New(apperror.StatusBadGateway, refused.Error(), err)
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	return apperror.New(apperror.StatusBadGateway, "Could not reach ClawHub. Check the internet connection and try again.", err)
}

func hubAddress(market valueobject.PluginSource, query url.Values, parts ...string) string {
	address := strings.TrimRight(market.URL, "/")
	for _, part := range parts {
		address += "/" + part
	}
	if len(query) > 0 {
		address += "?" + query.Encode()
	}
	return address
}

// packagePath writes a package name the way the registry's addresses do: the
// scope and the name are two segments.
func packagePath(name string) string {
	segments := strings.Split(name, "/")
	for i, segment := range segments {
		segments[i] = strings.Replace(url.PathEscape(segment), "%40", "@", 1)
	}
	return strings.Join(segments, "/")
}

// pause reports how long the registry still wants to be left alone.
func (h *hub) pause() error {
	h.mu.Lock()
	wait := time.Until(h.paused)
	h.mu.Unlock()
	if wait <= 0 {
		return nil
	}
	return apperror.New(http.StatusServiceUnavailable, fmt.Sprintf("ClawHub asks for a pause. Try again in %d seconds.", int(wait.Seconds())+1), errSlowDown)
}

func (h *hub) slowDown(res *http.Response) {
	wait := 30 * time.Second
	for _, name := range []string{"Retry-After", "RateLimit-Reset"} {
		if seconds, err := strconv.Atoi(strings.TrimSpace(res.Header.Get(name))); err == nil && seconds > 0 {
			wait = min(time.Duration(seconds)*time.Second, 15*time.Minute)
			break
		}
	}
	h.mu.Lock()
	h.paused = time.Now().Add(wait)
	h.mu.Unlock()
}

// hubRead asks one address, or takes the answer kept from a moment ago; ttl 0
// always asks. body makes it a POST.
func (f *Fetcher) hubRead(ctx context.Context, address string, body []byte, ttl time.Duration, into any) error {
	key := address + "\x00" + string(body)
	h := &f.hub
	h.mu.Lock()
	kept, ok := h.kept[key]
	h.mu.Unlock()
	if ok && ttl > 0 && time.Now().Before(kept.until) {
		return json.Unmarshal(kept.body, into)
	}
	if err := h.pause(); err != nil {
		return err
	}
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", wire.UserAgent())
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := f.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(res.Body, hubAnswer+1))
	if err != nil {
		return err
	}
	if res.StatusCode == http.StatusTooManyRequests || res.StatusCode == http.StatusServiceUnavailable && res.Header.Get("Retry-After") != "" {
		h.slowDown(res)
		return h.pause()
	}
	if res.StatusCode != http.StatusOK {
		return &hubRefused{status: res.StatusCode, text: shortText(string(answer), 300)}
	}
	if len(answer) > hubAnswer {
		return errors.New("the answer is too large")
	}
	if err := json.Unmarshal(answer, into); err != nil {
		return fmt.Errorf("read %s: %w", address, err)
	}
	if ttl > 0 {
		h.mu.Lock()
		if h.kept == nil || len(h.kept) >= hubKept {
			h.kept = map[string]hubKeep{}
		}
		h.kept[key] = hubKeep{body: answer, until: time.Now().Add(ttl)}
		h.mu.Unlock()
	}
	return nil
}

func shortText(text string, limit int) string {
	text = strings.TrimSpace(text)
	if runes := []rune(text); len(runes) > limit {
		return strings.TrimSpace(string(runes[:limit])) + "…"
	}
	return text
}

type hubStats struct {
	Downloads float64 `json:"downloads"`
}

type hubPackageRow struct {
	Name          string   `json:"name"`
	DisplayName   string   `json:"displayName"`
	Family        string   `json:"family"`
	Official      bool     `json:"isOfficial"`
	Summary       string   `json:"summary"`
	OwnerHandle   string   `json:"ownerHandle"`
	LatestVersion string   `json:"latestVersion"`
	Categories    []string `json:"categories"`
	Stats         hubStats `json:"stats"`
}

type hubSkillRow struct {
	Source        string   `json:"source"`
	OwnerHandle   string   `json:"ownerHandle"`
	Slug          string   `json:"slug"`
	DisplayName   string   `json:"displayName"`
	Summary       string   `json:"summary"`
	Official      bool     `json:"official"`
	Categories    []string `json:"categories"`
	Stats         hubStats `json:"stats"`
	Downloads     float64  `json:"downloads"`
	Version       string   `json:"version"`
	LatestVersion *struct {
		Version string `json:"version"`
	} `json:"latestVersion"`
	Metadata *hubSkillMetadata `json:"metadata"`
}

type hubSkillMetadata struct {
	OS []string `json:"os"`
}

type hubFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

type hubSecurity struct {
	Overview string `json:"overview"`
	Verdict  string `json:"verdict"`
	AuditURL string `json:"securityAuditUrl"`
	Trust    struct {
		ScanStatus string `json:"scanStatus"`
		Blocked    bool   `json:"blockedFromDownload"`
	} `json:"trust"`
}

type hubSkillVerdict struct {
	Slug     string   `json:"requestedSlug"`
	Owner    string   `json:"requestedOwnerHandle"`
	Reasons  []string `json:"reasons"`
	Overview string   `json:"overview"`
	AuditURL string   `json:"securityAuditUrl"`
	Security *struct {
		Status string `json:"status"`
	} `json:"security"`
}

// Browse answers one page of ClawHub. Its search ranks by itself and has no
// second page; its lists have one.
func (f *Fetcher) Browse(ctx context.Context, market valueobject.PluginSource, q valueobject.RegistryQuery) (valueobject.RegistryPage, error) {
	if err := market.Validate(); err != nil {
		return valueobject.RegistryPage{}, apperror.New(400, "invalid registry address", err)
	}
	q.Limit = min(max(q.Limit, 1), hubPage)
	query := url.Values{"limit": {strconv.Itoa(q.Limit)}}
	if q.Text != "" {
		query.Set("q", q.Text)
	} else {
		query.Set("sort", "recommended")
		if q.Category != "" {
			query.Set("sort", "downloads")
		}
		if q.Cursor != "" {
			query.Set("cursor", q.Cursor)
		}
	}
	if q.Category != "" {
		query.Set("category", q.Category)
	}
	var page valueobject.RegistryPage
	var err error
	if q.Kind == valueobject.RegistrySkills {
		page, err = f.browseSkills(ctx, market, q, query)
	} else {
		page, err = f.browsePlugins(ctx, market, q, query)
	}
	if err != nil {
		return valueobject.RegistryPage{}, hubError(err)
	}
	// The filter is an extra: a page without it still shows its plugins.
	page.Categories = f.hubCategories(ctx, market, q.Kind)
	return page, nil
}

func (f *Fetcher) hubCategories(ctx context.Context, market valueobject.PluginSource, kind valueobject.RegistryKind) []valueobject.RegistryCategory {
	where := "api/v1/plugins/categories"
	if kind == valueobject.RegistrySkills {
		where = "api/v1/skills/-/categories"
	}
	var answer struct {
		Categories []struct {
			Slug  string `json:"slug"`
			Label string `json:"label"`
		} `json:"categories"`
	}
	if err := f.hubRead(ctx, hubAddress(market, nil, where), nil, hubCategoryTTL, &answer); err != nil {
		return nil
	}
	out := make([]valueobject.RegistryCategory, 0, len(answer.Categories))
	for _, item := range answer.Categories {
		if item.Slug != "" {
			out = append(out, valueobject.RegistryCategory{Key: item.Slug, Title: cmp.Or(item.Label, item.Slug)})
		}
	}
	return out
}

func (f *Fetcher) browsePlugins(ctx context.Context, market valueobject.PluginSource, q valueobject.RegistryQuery, query url.Values) (valueobject.RegistryPage, error) {
	var page valueobject.RegistryPage
	var rows []hubPackageRow
	if q.Text != "" {
		var answer struct {
			Results []struct {
				Package hubPackageRow `json:"package"`
			} `json:"results"`
		}
		if err := f.hubRead(ctx, hubAddress(market, query, "api/v1/plugins/search"), nil, hubListTTL, &answer); err != nil {
			return page, err
		}
		for _, item := range answer.Results {
			rows = append(rows, item.Package)
		}
	} else {
		// A bundle is a package in a format NusaShell reads; the rest is code
		// for OpenClaw, which a few also ship as a portable package.
		where := "api/v1/bundle-plugins"
		if q.All {
			where = "api/v1/plugins"
		}
		var answer struct {
			Items      []hubPackageRow `json:"items"`
			NextCursor string          `json:"nextCursor"`
		}
		if err := f.hubRead(ctx, hubAddress(market, query, where), nil, hubListTTL, &answer); err != nil {
			return page, err
		}
		rows, page.Next = answer.Items, answer.NextCursor
	}
	rows = slices.DeleteFunc(rows, func(row hubPackageRow) bool {
		return row.Name == "" || row.Family != "bundle-plugin" && row.Family != "code-plugin"
	})
	entries := make([]valueobject.PluginMarketplaceEntry, len(rows))
	f.hubEach(ctx, len(rows), func(ctx context.Context, i int) { entries[i] = f.pluginListing(ctx, market, rows[i]) })
	for _, entry := range entries {
		if !entry.Installable && !q.All && entry.Reason == hubNative {
			page.Hidden++
			continue
		}
		page.Entries = append(page.Entries, entry)
	}
	return page, nil
}

// hubEach runs work for each row of a page, a few at a time. Once the page has
// waited long enough the remaining rows are still built, without their checks.
func (f *Fetcher) hubEach(ctx context.Context, n int, work func(context.Context, int)) {
	ctx, stop := context.WithTimeout(ctx, hubCheckTime)
	defer stop()
	next := make(chan int)
	var wg sync.WaitGroup
	for range min(n, hubChecks) {
		wg.Go(func() {
			for i := range next {
				work(ctx, i)
			}
		})
	}
	for i := range n {
		next <- i
	}
	close(next)
	wg.Wait()
}

func (f *Fetcher) pluginListing(ctx context.Context, market valueobject.PluginSource, row hubPackageRow) valueobject.PluginMarketplaceEntry {
	entry := pluginEntry(market, row)
	if row.LatestVersion == "" {
		entry.Reason = hubNoRelease
		return entry
	}
	name := packagePath(row.Name)
	entry.Installable = true
	if row.Family == "code-plugin" {
		entry.Source.Format = enum.PluginFormatAgentPlugins
		portable, err := f.hubPortable(ctx, market, row.Name, row.LatestVersion)
		if err != nil {
			entry.Unchecked = true
		} else if !portable {
			entry.Installable, entry.Reason = false, hubNative
			return entry
		}
	}
	var security hubSecurity
	if err := f.hubRead(ctx, hubAddress(market, nil, "api/v1/packages", name, "versions", url.PathEscape(row.LatestVersion), "security"), nil, hubScanTTL, &security); err == nil {
		entry.Scan = pluginScan(security)
	}
	if entry.Scan != nil && entry.Scan.Blocked {
		entry.Installable, entry.Reason = false, hubBlocked(*entry.Scan)
	}
	return entry
}

// hubPortable asks whether a release has the manifest of a portable package at
// its root. A release never changes, so neither does the answer.
func (f *Fetcher) hubPortable(ctx context.Context, market valueobject.PluginSource, name, version string) (bool, error) {
	address := hubAddress(market, url.Values{"path": {"plugin.json"}, "version": {version}}, "api/v1/packages", packagePath(name), "file")
	f.hub.mu.Lock()
	portable, ok := f.hub.portable[address]
	f.hub.mu.Unlock()
	if ok {
		return portable, nil
	}
	var manifest map[string]any
	err := f.hubRead(ctx, address, nil, 0, &manifest)
	if refused, ok := errors.AsType[*hubRefused](err); err != nil && (!ok || refused.status != http.StatusNotFound) {
		return false, err
	}
	f.hub.mu.Lock()
	defer f.hub.mu.Unlock()
	if f.hub.portable == nil || len(f.hub.portable) >= 10*hubKept {
		f.hub.portable = map[string]bool{}
	}
	f.hub.portable[address] = err == nil
	return err == nil, nil
}

// pluginEntry is what a listing says about a package, without its release.
func pluginEntry(market valueobject.PluginSource, row hubPackageRow) valueobject.PluginMarketplaceEntry {
	owner, base := row.OwnerHandle, row.Name
	if scope, name, ok := strings.Cut(strings.TrimPrefix(row.Name, "@"), "/"); ok {
		owner, base = scope, name
	}
	entry := valueobject.PluginMarketplaceEntry{Ref: row.Name, Title: cmp.Or(strings.TrimSpace(row.DisplayName), row.Name),
		Description: strings.TrimSpace(row.Summary), Version: row.LatestVersion, Publisher: owner, Tier: "community",
		Downloads: int64(row.Stats.Downloads),
		Source:    valueobject.PluginSource{Kind: enum.PluginSourceClawHub, URL: market.URL, Package: row.Name, Version: row.LatestVersion}}
	if owner != "" {
		entry.Homepage = hubAddress(market, nil, url.PathEscape(owner), "plugins", url.PathEscape(base))
		// A bare name means an official plugin to the registry, so a name
		// without a scope is asked for with its publisher.
		entry.Ref = "@" + owner + "/" + base
		entry.Source.Package = entry.Ref
	}
	if row.Official {
		entry.Tier = "official"
	}
	if len(row.Categories) > 0 {
		entry.Category = row.Categories[0]
	}
	entry.Name = base
	return entry
}

func (f *Fetcher) browseSkills(ctx context.Context, market valueobject.PluginSource, q valueobject.RegistryQuery, query url.Values) (valueobject.RegistryPage, error) {
	var page valueobject.RegistryPage
	var rows []hubSkillRow
	if q.Text != "" {
		var answer struct {
			Results []hubSkillRow `json:"results"`
		}
		if err := f.hubRead(ctx, hubAddress(market, query, "api/v1/search"), nil, hubListTTL, &answer); err != nil {
			return page, err
		}
		// The search also names skills of another site, which ClawHub neither
		// keeps nor hands out.
		rows = slices.DeleteFunc(answer.Results, func(row hubSkillRow) bool { return row.Source != "" && row.Source != "clawhub" })
	} else {
		var answer struct {
			Items      []hubSkillRow `json:"items"`
			NextCursor string        `json:"nextCursor"`
		}
		if err := f.hubRead(ctx, hubAddress(market, query, "api/v1/skills"), nil, hubListTTL, &answer); err != nil {
			return page, err
		}
		rows, page.Next = answer.Items, answer.NextCursor
	}
	type key struct{ owner, slug string }
	at := map[key]int{}
	type item struct {
		Slug    string `json:"slug"`
		Owner   string `json:"ownerHandle"`
		Version string `json:"version"`
	}
	var ask []item
	for _, row := range rows {
		if row.Slug == "" || row.OwnerHandle == "" {
			continue
		}
		entry := skillEntry(market, row)
		if entry.Version != "" {
			entry.Installable = true
			id := key{strings.ToLower(row.OwnerHandle), row.Slug}
			if _, twice := at[id]; twice {
				continue
			}
			at[id] = len(page.Entries)
			ask = append(ask, item{Slug: id.slug, Owner: id.owner, Version: entry.Version})
		} else {
			entry.Reason = hubOnGitHub
		}
		page.Entries = append(page.Entries, entry)
	}
	if len(ask) == 0 {
		return page, nil
	}
	body, err := json.Marshal(map[string]any{"items": ask})
	if err != nil {
		return page, err
	}
	wait, stop := context.WithTimeout(ctx, hubCheckTime)
	defer stop()
	verdicts, err := f.skillVerdicts(wait, market, body, hubScanTTL)
	if err != nil {
		// The list stands without its badges; an install reads the scan again.
		return page, ctx.Err()
	}
	for _, verdict := range verdicts {
		i, ok := at[key{strings.ToLower(verdict.Owner), verdict.Slug}]
		if !ok || verdict.Security == nil {
			continue
		}
		scan := skillScan(verdict)
		page.Entries[i].Scan = &scan
		if scan.Blocked {
			page.Entries[i].Installable, page.Entries[i].Reason = false, hubBlocked(scan)
		}
	}
	return page, nil
}

func (f *Fetcher) skillVerdicts(ctx context.Context, market valueobject.PluginSource, body []byte, ttl time.Duration) ([]hubSkillVerdict, error) {
	var answer struct {
		Items []hubSkillVerdict `json:"items"`
	}
	err := f.hubRead(ctx, hubAddress(market, nil, "api/v1/skills/-/security-verdicts"), body, ttl, &answer)
	return answer.Items, err
}

// skillEntry is what a listing says about a skill. A skill is a package of its
// own kind, so its source names the publisher and the bare format.
func skillEntry(market valueobject.PluginSource, row hubSkillRow) valueobject.PluginMarketplaceEntry {
	version := row.Version
	if row.LatestVersion != nil {
		version = row.LatestVersion.Version
	}
	owner := strings.ToLower(row.OwnerHandle)
	entry := valueobject.PluginMarketplaceEntry{Name: row.Slug, Ref: owner + "/skills/" + row.Slug, Title: cmp.Or(strings.TrimSpace(row.DisplayName), row.Slug),
		Description: strings.TrimSpace(row.Summary), Version: version, Publisher: owner, Tier: "community",
		Downloads: int64(max(row.Downloads, row.Stats.Downloads)),
		Homepage:  hubAddress(market, nil, url.PathEscape(owner), "skills", url.PathEscape(row.Slug)),
		Source: valueobject.PluginSource{Kind: enum.PluginSourceClawHub, URL: market.URL, Package: "@" + owner + "/" + row.Slug, Version: version,
			Format: enum.PluginFormatBare}}
	if row.Official {
		entry.Tier = "official"
	}
	if len(row.Categories) > 0 {
		entry.Category = row.Categories[0]
	}
	if row.Metadata != nil {
		entry.Systems = hubSystems(row.Metadata.OS)
	}
	return entry
}

func hubSystems(names []string) []string {
	var out []string
	for _, name := range names {
		switch name = strings.ToLower(strings.TrimSpace(name)); name {
		case "macos":
			name = "darwin"
		case "win32":
			name = "windows"
		}
		if name != "" {
			out = append(out, name)
		}
	}
	return out
}

// hubVerdict reads one of the registry's status words. Two words about the same
// release are joined to the worse one.
func hubVerdict(words ...string) valueobject.PluginScanVerdict {
	order := []valueobject.PluginScanVerdict{valueobject.PluginScanClean, valueobject.PluginScanNone, valueobject.PluginScanReview, valueobject.PluginScanMalicious}
	worst := 0
	for _, word := range words {
		verdict := valueobject.PluginScanNone
		switch strings.ToLower(strings.TrimSpace(word)) {
		case "clean", "benign":
			verdict = valueobject.PluginScanClean
		case "suspicious", "review", "warn", "warning":
			verdict = valueobject.PluginScanReview
		case "malicious":
			verdict = valueobject.PluginScanMalicious
		}
		worst = max(worst, slices.Index(order, verdict))
	}
	return order[worst]
}

func pluginScan(security hubSecurity) *valueobject.PluginScan {
	words := []string{security.Trust.ScanStatus}
	if security.Verdict != "" {
		words = append(words, security.Verdict)
	}
	return &valueobject.PluginScan{Verdict: hubVerdict(words...), Summary: shortText(security.Overview, 2000), URL: hubLink(security.AuditURL), Blocked: security.Trust.Blocked}
}

func skillScan(verdict hubSkillVerdict) valueobject.PluginScan {
	scan := valueobject.PluginScan{Verdict: valueobject.PluginScanNone, Summary: shortText(verdict.Overview, 2000), URL: hubLink(verdict.AuditURL)}
	if verdict.Security != nil {
		scan.Verdict = hubVerdict(verdict.Security.Status)
	}
	if slices.Contains(verdict.Reasons, "moderation.malware_blocked") {
		scan.Verdict = valueobject.PluginScanMalicious
	}
	scan.Blocked = scan.Verdict == valueobject.PluginScanMalicious
	return scan
}

func hubLink(address string) string {
	if strings.HasPrefix(address, "https://") {
		return address
	}
	return ""
}

func hubBlocked(scan valueobject.PluginScan) string {
	if scan.Verdict == valueobject.PluginScanMalicious {
		return "ClawHub's scan calls this version malicious and does not hand it out."
	}
	return "ClawHub has withdrawn this version and does not hand it out."
}

// Release answers one package at one version, read now: its files, whose
// digest the install has to match, and its scan.
func (f *Fetcher) Release(ctx context.Context, market valueobject.PluginSource, ref, version string) (valueobject.PluginMarketplaceEntry, error) {
	if err := market.Validate(); err != nil {
		return valueobject.PluginMarketplaceEntry{}, apperror.New(400, "invalid registry address", err)
	}
	// The reference goes into an address, so only a name gets that far.
	owner, slug, skill := strings.Cut(ref, "/skills/")
	probe := valueobject.PluginSource{Kind: enum.PluginSourceClawHub, URL: market.URL, Package: ref, Version: version}
	if skill {
		probe.Package = "@" + owner + "/" + slug
	}
	if err := probe.Validate(); err != nil || probe.Package == "" {
		return valueobject.PluginMarketplaceEntry{}, apperror.New(400, "a ClawHub package is @publisher/name, and a skill is publisher/skills/name", err)
	}
	var entry valueobject.PluginMarketplaceEntry
	var err error
	if skill {
		entry, err = f.skillRelease(ctx, market, owner, slug, version)
	} else {
		entry, err = f.pluginRelease(ctx, market, ref, version)
	}
	if err != nil {
		return valueobject.PluginMarketplaceEntry{}, hubError(err)
	}
	return entry, nil
}

func (f *Fetcher) pluginRelease(ctx context.Context, market valueobject.PluginSource, ref, version string) (valueobject.PluginMarketplaceEntry, error) {
	var detail struct {
		Package *hubPackageRow `json:"package"`
		Owner   *struct {
			Handle string `json:"handle"`
		} `json:"owner"`
		Version *struct {
			Version string    `json:"version"`
			Files   []hubFile `json:"files"`
		} `json:"version"`
		Security *hubSecurity `json:"security"`
	}
	query := url.Values{}
	if version != "" {
		query.Set("version", version)
	}
	if err := f.hubRead(ctx, hubAddress(market, query, "api/v1/packages", packagePath(ref), "detail"), nil, 0, &detail); err != nil {
		return valueobject.PluginMarketplaceEntry{}, err
	}
	if detail.Package == nil {
		return valueobject.PluginMarketplaceEntry{}, &hubRefused{status: http.StatusNotFound, text: "Package not found"}
	}
	row := *detail.Package
	if row.OwnerHandle == "" && detail.Owner != nil {
		row.OwnerHandle = detail.Owner.Handle
	}
	entry := pluginEntry(market, row)
	if detail.Version == nil || detail.Version.Version == "" {
		entry.Reason = hubNoRelease
		return entry, nil
	}
	entry.Version, entry.Source.Version = detail.Version.Version, detail.Version.Version
	entry.Scan = &valueobject.PluginScan{Verdict: valueobject.PluginScanNone}
	if detail.Security != nil {
		entry.Scan = pluginScan(*detail.Security)
	}
	if row.Family == "code-plugin" {
		entry.Source.Format = enum.PluginFormatAgentPlugins
		if !slices.ContainsFunc(detail.Version.Files, func(file hubFile) bool { return file.Path == "plugin.json" }) {
			entry.Reason = hubNative
			return entry, nil
		}
	} else if row.Family != "bundle-plugin" {
		entry.Reason = "It is a " + row.Family + ", which NusaShell does not install."
		return entry, nil
	}
	return pinRelease(entry, detail.Version.Files), nil
}

func (f *Fetcher) skillRelease(ctx context.Context, market valueobject.PluginSource, owner, slug, version string) (valueobject.PluginMarketplaceEntry, error) {
	who := url.Values{"ownerHandle": {owner}}
	var detail struct {
		Skill  *hubSkillRow `json:"skill"`
		Latest *struct {
			Version string `json:"version"`
		} `json:"latestVersion"`
		Metadata *hubSkillMetadata `json:"metadata"`
	}
	where := hubAddress(market, nil, "api/v1/skills", url.PathEscape(slug))
	if err := f.hubRead(ctx, where+"?"+who.Encode(), nil, 0, &detail); err != nil {
		return valueobject.PluginMarketplaceEntry{}, err
	}
	if detail.Skill == nil {
		return valueobject.PluginMarketplaceEntry{}, &hubRefused{status: http.StatusNotFound, text: "Skill not found"}
	}
	row := *detail.Skill
	row.OwnerHandle, row.LatestVersion, row.Metadata = owner, detail.Latest, detail.Metadata
	entry := skillEntry(market, row)
	if version != "" {
		entry.Version, entry.Source.Version = version, version
	}
	if entry.Version == "" {
		entry.Reason = hubOnGitHub
		return entry, nil
	}
	body, err := json.Marshal(map[string]any{"items": []map[string]string{{"slug": slug, "ownerHandle": owner, "version": entry.Version}}})
	if err != nil {
		return entry, err
	}
	verdicts, err := f.skillVerdicts(ctx, market, body, 0)
	if err != nil {
		return entry, err
	}
	entry.Scan = &valueobject.PluginScan{Verdict: valueobject.PluginScanNone}
	if len(verdicts) == 1 && verdicts[0].Security != nil {
		scan := skillScan(verdicts[0])
		entry.Scan = &scan
	}
	var release struct {
		Version struct {
			Files []hubFile `json:"files"`
		} `json:"version"`
	}
	err = f.hubRead(ctx, where+"/versions/"+url.PathEscape(entry.Version)+"?"+who.Encode(), nil, 0, &release)
	if refused, ok := errors.AsType[*hubRefused](err); ok && refused.status != http.StatusNotFound {
		// Moderation answers here with its reason.
		entry.Reason = "ClawHub does not hand this version out: " + refused.text
		entry.Scan.Blocked = true
		return entry, nil
	}
	if err != nil {
		return entry, err
	}
	return pinRelease(entry, release.Version.Files), nil
}

// pinRelease fixes the entry to the files the registry lists, when it may be
// installed at all.
func pinRelease(entry valueobject.PluginMarketplaceEntry, files []hubFile) valueobject.PluginMarketplaceEntry {
	if entry.Scan.Blocked {
		entry.Reason = hubBlocked(*entry.Scan)
		return entry
	}
	listed := make([]valueobject.RegistryFile, 0, len(files))
	for _, file := range files {
		if len(file.SHA256) != 64 {
			entry.Reason = "ClawHub lists no checksum for its files, so the download could not be checked."
			return entry
		}
		listed = append(listed, valueobject.RegistryFile{Path: file.Path, SHA256: file.SHA256})
	}
	if len(listed) == 0 {
		entry.Reason = "ClawHub lists no files for this version."
		return entry
	}
	entry.Source.SHA = valueobject.RegistryDigest(listed)
	entry.Installable = true
	return entry
}

// fetchClawHub downloads one pinned release and refuses it unless its files are
// exactly the ones the source's digest was made of.
func (f *Fetcher) fetchClawHub(ctx context.Context, tmp string, src valueobject.PluginSource) (string, error) {
	if !src.Pinned() {
		return "", errors.New("a ClawHub release is installed at a fixed version")
	}
	skill := src.Format == enum.PluginFormatBare
	scope, base, _ := strings.Cut(strings.TrimPrefix(src.Package, "@"), "/")
	var address string
	if skill {
		address = hubAddress(src, url.Values{"slug": {base}, "ownerHandle": {scope}, "version": {src.Version}}, "api/v1/download")
	} else {
		// The registry knows an unscoped package by its publisher too, and
		// answers the name its downloads go by.
		var detail struct {
			Package *hubPackageRow `json:"package"`
		}
		if err := f.hubRead(ctx, hubAddress(src, nil, "api/v1/packages", packagePath(src.Package)), nil, hubListTTL, &detail); err != nil {
			return "", err
		}
		if detail.Package == nil || detail.Package.Name == "" {
			return "", &hubRefused{status: http.StatusNotFound, text: "Package not found"}
		}
		address = hubAddress(src, url.Values{"version": {src.Version}}, "api/v1/packages", packagePath(detail.Package.Name), "download")
	}
	file := filepath.Join(tmp, "package.zip")
	if err := f.hubDownload(ctx, address, file); err != nil {
		return "", err
	}
	zr, err := zip.OpenReader(file)
	if err != nil {
		return "", fmt.Errorf("read the download: %w", err)
	}
	var size uint64
	for _, item := range zr.File {
		size += item.UncompressedSize64
	}
	if err := zr.Close(); err != nil {
		return "", err
	}
	if size > hubPackage {
		return "", errors.New("the package is larger than 200 MB")
	}
	dir := filepath.Join(tmp, base)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", err
	}
	inPackage := func(name string) string { return strings.TrimPrefix(name, "package/") }
	if skill {
		inPackage = nil
	}
	if err := archive.Unpack(file, dir, inPackage); err != nil {
		return "", fmt.Errorf("unpack the download: %w", err)
	}
	files, err := listFiles(dir)
	if err != nil {
		return "", err
	}
	if valueobject.RegistryDigest(files) != src.SHA {
		// The registry puts a note of its own beside a skill's files.
		i := slices.IndexFunc(files, func(file valueobject.RegistryFile) bool { return file.Path == "_meta.json" })
		if !skill || i < 0 || valueobject.RegistryDigest(slices.Delete(files, i, i+1)) != src.SHA {
			return "", apperror.NewCoded(409, "plugin_package_changed", "The download is not the package ClawHub checked: its files differ from the list. Nothing was installed.", nil)
		}
		if err := os.Remove(filepath.Join(dir, "_meta.json")); err != nil {
			return "", err
		}
	}
	if skill {
		return dir, readySkill(dir)
	}
	return dir, nil
}

func (f *Fetcher) hubDownload(ctx context.Context, address, file string) error {
	if err := f.hub.pause(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", wire.UserAgent())
	// A package takes longer than an answer; the caller's context ends it.
	client := *f.http
	client.Timeout = 5 * time.Minute
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusTooManyRequests {
		f.hub.slowDown(res)
		return f.hub.pause()
	}
	if res.StatusCode != http.StatusOK {
		text, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return &hubRefused{status: res.StatusCode, text: shortText(string(text), 300)}
	}
	out, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(res.Body, hubPackage+1))
	if err = errors.Join(err, out.Close()); err != nil {
		return err
	}
	if n > hubPackage {
		return errors.New("the package is larger than 200 MB")
	}
	return nil
}

// listFiles hashes every file under dir. A zip from the registry carries no
// file modes, so a script or program in it is made runnable on the way.
func listFiles(dir string) ([]valueobject.RegistryFile, error) {
	var files []valueobject.RegistryFile
	err := filepath.WalkDir(dir, func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, name)
		if err != nil {
			return err
		}
		in, err := os.Open(name)
		if err != nil {
			return err
		}
		sum := sha256.New()
		head := make([]byte, 4)
		n, err := io.ReadFull(in, head)
		if err == nil || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			sum.Write(head[:n])
			_, err = io.Copy(sum, in)
		}
		if err = errors.Join(err, in.Close()); err != nil {
			return err
		}
		if runs(head[:n]) {
			if err := os.Chmod(name, 0o755); err != nil {
				return err
			}
		}
		files = append(files, valueobject.RegistryFile{Path: filepath.ToSlash(rel), SHA256: hex.EncodeToString(sum.Sum(nil))})
		return nil
	})
	return files, err
}

// runs recognises a script with an interpreter line, a Linux program, and a
// macOS program.
func runs(head []byte) bool {
	for _, magic := range []string{"#!", "\x7fELF", "\xcf\xfa\xed\xfe", "\xca\xfe\xba\xbe"} {
		if bytes.HasPrefix(head, []byte(magic)) {
			return true
		}
	}
	return false
}

// readySkill gives the skill's file the name NusaShell reads, and refuses one
// that would install and never show up: a skill needs a name and a description.
func readySkill(dir string) error {
	names, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	found := ""
	for _, want := range []string{"SKILL.md", "skill.md", "skills.md"} {
		if slices.ContainsFunc(names, func(d fs.DirEntry) bool { return d.Name() == want && d.Type().IsRegular() }) {
			found = want
			break
		}
	}
	unreadable := func(why string, err error) error {
		return apperror.NewCoded(409, "plugin_not_portable", "NusaShell cannot read this skill: "+why+" Nothing was installed.", err)
	}
	if found == "" {
		return unreadable("it has no SKILL.md.", nil)
	}
	raw, err := os.ReadFile(filepath.Join(dir, found))
	if err != nil {
		return err
	}
	text, ok := strings.CutPrefix(strings.ReplaceAll(string(raw), "\r\n", "\n")+"\n", "---\n")
	block, _, closed := strings.Cut(text, "\n---\n")
	if !ok || !closed {
		return unreadable("its SKILL.md does not start with a name and a description.", nil)
	}
	var head struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal([]byte(block), &head); err != nil || strings.TrimSpace(head.Name) == "" || strings.TrimSpace(head.Description) == "" {
		return unreadable("its SKILL.md does not start with a name and a description.", err)
	}
	if found != "SKILL.md" {
		return os.Rename(filepath.Join(dir, found), filepath.Join(dir, "SKILL.md"))
	}
	return nil
}
