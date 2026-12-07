// Package favicon fetches provider site icons. It is the only network
// boundary for that lookup; callers receive already sniffed image bytes or
// an error, never partially validated content.
package favicon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/html"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

const (
	requestTimeout = 5 * time.Second
	imageCap       = 256 << 10
	htmlCap        = 512 << 10
	maxRedirects   = 3
)

// Source fetches icons through its injected client. Tests rewrite or dial
// through that client; there is no global network seam.
type Source struct {
	client *http.Client
}

func New(client *http.Client) *Source {
	if client == nil {
		client = http.DefaultClient
	}
	return &Source{client: client}
}

// Fetch probes the endpoint origin's favicon.ico, then icon links in its
// HTML, then repeats both once on the parent domain of a host with at least
// three labels.
func (s *Source) Fetch(ctx context.Context, endpoint string) (valueobject.Icon, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return valueobject.Icon{}, fmt.Errorf("favicon: endpoint is not an absolute URL")
	}
	icon, err := s.fetchOrigin(ctx, u)
	if err == nil {
		return icon, nil
	}
	if parent := parentHost(u); parent != "" {
		q := *u
		q.Host = parent
		if icon, parentErr := s.fetchOrigin(ctx, &q); parentErr == nil {
			return icon, nil
		}
	}
	return valueobject.Icon{}, err
}

func (s *Source) fetchOrigin(ctx context.Context, endpoint *url.URL) (valueobject.Icon, error) {
	origin := (&url.URL{Scheme: endpoint.Scheme, Host: endpoint.Host}).String()
	var last error
	if icon, err := s.fetchImage(ctx, origin+"/favicon.ico"); err == nil {
		return icon, nil
	} else {
		last = err
	}
	page, finalURL, err := s.fetchBytes(ctx, origin+"/", htmlCap)
	if err != nil {
		return valueobject.Icon{}, err
	}
	for _, href := range iconHrefs(page, finalURL) {
		if icon, err := s.fetchImage(ctx, href); err == nil {
			return icon, nil
		} else {
			last = err
		}
	}
	if last == nil {
		last = errors.New("favicon: no icon link")
	}
	return valueobject.Icon{}, last
}

func parentHost(u *url.URL) string {
	host := u.Hostname()
	if net.ParseIP(host) != nil {
		return ""
	}
	labels := strings.Split(host, ".")
	if len(labels) < 3 {
		return ""
	}
	parent := strings.Join(labels[1:], ".")
	if port := u.Port(); port != "" {
		return net.JoinHostPort(parent, port)
	}
	return parent
}

func (s *Source) fetchImage(ctx context.Context, raw string) (valueobject.Icon, error) {
	body, _, err := s.fetchBytes(ctx, raw, imageCap)
	if err != nil {
		return valueobject.Icon{}, err
	}
	mime := sniff(body)
	if mime == "" {
		return valueobject.Icon{}, fmt.Errorf("favicon: %s is not a supported image", raw)
	}
	return valueobject.Icon{Bytes: body, MIME: mime}, nil
}

func (s *Source) fetchBytes(ctx context.Context, raw string, cap int64) ([]byte, *url.URL, error) {
	reqCtx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", "nusashell")
	client := *s.client
	client.CheckRedirect = func(_ *http.Request, via []*http.Request) error {
		if len(via) > maxRedirects {
			return errors.New("favicon: too many redirects")
		}
		return nil
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("favicon: fetch %s: %w", raw, err)
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, nil, fmt.Errorf("favicon: %s answered %s", raw, res.Status)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, cap+1))
	if err != nil {
		return nil, nil, fmt.Errorf("favicon: read %s: %w", raw, err)
	}
	if int64(len(body)) > cap {
		return nil, nil, fmt.Errorf("favicon: %s exceeds %d bytes", raw, cap)
	}
	return body, res.Request.URL, nil
}

func iconHrefs(page []byte, base *url.URL) []string {
	doc, err := html.Parse(bytes.NewReader(page))
	if err != nil {
		return nil
	}
	var out []string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && strings.EqualFold(n.Data, "link") {
			var rel, href string
			for _, attr := range n.Attr {
				switch strings.ToLower(attr.Key) {
				case "rel":
					rel = attr.Val
				case "href":
					href = attr.Val
				}
			}
			if iconRel(rel) && href != "" {
				if u, err := base.Parse(href); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
					out = append(out, u.String())
				}
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
	return out
}

func iconRel(rel string) bool {
	for token := range strings.FieldsSeq(strings.ToLower(rel)) {
		if token == "icon" || token == "apple-touch-icon" {
			return true
		}
	}
	return false
}

func sniff(body []byte) string {
	switch {
	case len(body) >= 8 && bytes.Equal(body[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "image/png"
	case len(body) >= 4 && bytes.Equal(body[:4], []byte{0, 0, 1, 0}):
		return "image/vnd.microsoft.icon"
	case len(body) >= 6 && (bytes.Equal(body[:6], []byte("GIF87a")) || bytes.Equal(body[:6], []byte("GIF89a"))):
		return "image/gif"
	case len(body) >= 3 && body[0] == 0xff && body[1] == 0xd8 && body[2] == 0xff:
		return "image/jpeg"
	case len(body) >= 12 && bytes.Equal(body[:4], []byte("RIFF")) && bytes.Equal(body[8:12], []byte("WEBP")):
		return "image/webp"
	}
	text := bytes.TrimLeft(body, " \t\r\n\xef\xbb\xbf")
	if len(text) >= 4 && strings.EqualFold(string(text[:4]), "<svg") {
		return "image/svg+xml"
	}
	return ""
}
