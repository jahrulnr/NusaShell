// Package release is the outbound release adapter: it asks the GitHub Releases
// API for the newest published release of the project and streams the files
// attached to it.
package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// maxBody caps the release listing. The body is a list of up to 100 releases
// with their notes, so it is far larger than one release document.
const maxBody = 16 << 20

// GitHub reads releases and downloads their files over HTTPS. The client
// carries no global timeout: each call is bounded by the context its caller
// passes, because a binary download legitimately outlasts any fixed deadline.
type GitHub struct {
	client    *http.Client
	baseURL   string
	repo      string
	tagPrefix string
	agent     string
}

// NewGitHub binds the adapter to an API base (https://api.github.com in
// production), an owner/name repository, the tag prefix its releases carry
// ("" for the product's own X.Y.Z tags, "desktop-v" for the Desktop
// releases), and the User-Agent GitHub requires.
func NewGitHub(client *http.Client, baseURL, repo, tagPrefix, userAgent string) *GitHub {
	return &GitHub{client: client, baseURL: strings.TrimRight(baseURL, "/"), repo: repo, tagPrefix: tagPrefix, agent: userAgent}
}

// Latest lists /repos/{repo}/releases and returns the highest published
// (not draft, not prerelease) release whose tag is tagPrefix + MAJOR.MINOR.PATCH.
func (g *GitHub) Latest(ctx context.Context) (valueobject.Release, error) {
	req, err := g.request(ctx, g.baseURL+"/repos/"+g.repo+"/releases?per_page=100")
	if err != nil {
		return valueobject.Release{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	res, err := g.client.Do(req)
	if err != nil {
		return valueobject.Release{}, fmt.Errorf("release check: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return valueobject.Release{}, fmt.Errorf("release check: GitHub answered %s", res.Status)
	}
	var docs []struct {
		TagName     string    `json:"tag_name"`
		HTMLURL     string    `json:"html_url"`
		Body        string    `json:"body"`
		PublishedAt time.Time `json:"published_at"`
		Draft       bool      `json:"draft"`
		Prerelease  bool      `json:"prerelease"`
		Assets      []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
			Size int64  `json:"size"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxBody)).Decode(&docs); err != nil {
		return valueobject.Release{}, fmt.Errorf("release check: decode: %w", err)
	}
	var best valueobject.Release
	var bestVersion valueobject.Version
	found := false
	for _, doc := range docs {
		if doc.Draft || doc.Prerelease || !strings.HasPrefix(doc.TagName, g.tagPrefix) {
			continue
		}
		version, err := valueobject.ParseVersion(strings.TrimPrefix(doc.TagName, g.tagPrefix))
		if err != nil {
			continue
		}
		if found && !version.NewerThan(bestVersion) {
			continue
		}
		assets := make([]valueobject.Asset, 0, len(doc.Assets))
		for _, a := range doc.Assets {
			asset, err := valueobject.NewAsset(a.Name, a.URL, a.Size)
			if err != nil {
				return valueobject.Release{}, fmt.Errorf("release check: %w", err)
			}
			assets = append(assets, asset)
		}
		rel, err := valueobject.NewRelease(version, doc.HTMLURL, doc.Body, doc.PublishedAt, assets)
		if err != nil {
			return valueobject.Release{}, fmt.Errorf("release check: %w", err)
		}
		best, bestVersion, found = rel, version, true
	}
	if !found {
		return valueobject.Release{}, fmt.Errorf("release check: no published release tagged %sMAJOR.MINOR.PATCH", g.tagPrefix)
	}
	return best, nil
}

// Fetch streams the file at url into dst and refuses anything larger than
// limit. A non-200 answer fails before any byte reaches dst.
func (g *GitHub) Fetch(ctx context.Context, url string, dst io.Writer, limit int64) (int64, error) {
	req, err := g.request(ctx, url)
	if err != nil {
		return 0, err
	}
	res, err := g.client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("download: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("download: %s answered %s", url, res.Status)
	}
	// Copy only the accepted span. Reading limit+1 into dst wrote the
	// byte that proves the refusal, leaving a staging writer with
	// corrupt content despite the failure — the deciding byte is
	// consumed from the body instead, never stored.
	n, err := io.Copy(dst, io.LimitReader(res.Body, limit))
	if err != nil {
		return n, fmt.Errorf("download: %w", err)
	}
	if _, err := io.CopyN(io.Discard, res.Body, 1); err == nil {
		return n, fmt.Errorf("download: file exceeds %d bytes", limit)
	} else if !errors.Is(err, io.EOF) {
		return n, fmt.Errorf("download: %w", err)
	}
	return n, nil
}

func (g *GitHub) request(ctx context.Context, url string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", g.agent)
	return req, nil
}
