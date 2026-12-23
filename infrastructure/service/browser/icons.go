package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/chromedp/cdproto/cdp"
	cdpio "github.com/chromedp/cdproto/io"
	"github.com/chromedp/cdproto/network"
	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// iconWait bounds finding and loading a page's icon.
const iconWait = 15 * time.Second

// iconLinksJS answers the page's icon addresses, best first: the smallest one
// sharp enough for a tab, else the largest, at most three, and then the
// site's /favicon.ico.
const iconLinksJS = `(() => {
  if (!/^https?:$/.test(location.protocol)) return [];
  const size = (l) => /svg/i.test(l.type) || /\.svg([?#]|$)/i.test(l.href) || /any/i.test(l.sizes.value)
    ? 32 : Math.max(0, ...[...l.sizes].map((s) => parseInt(s, 10) || 0)) || 16;
  const rank = (n) => n >= 32 ? n : 100000 - n;
  const links = [...document.querySelectorAll('link[rel~="icon" i][href]')]
    .filter((l) => !l.media || matchMedia(l.media).matches)
    .sort((a, b) => rank(size(a)) - rank(size(b)))
    .slice(0, 3).map((l) => l.href);
  return [...new Set([...links, new URL('/favicon.ico', location.href).href])];
})()`

// Icon returns the icon of the site the tab shows; false when it has none.
func (s *Session) Icon() (dservice.BrowserIcon, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.icon, s.icon.ID != ""
}

// refreshIcon looks up the page's icon. With force it loads it again even
// when the page names the same addresses as last time.
func (s *Session) refreshIcon(force bool) {
	s.iconMu.Lock()
	defer s.iconMu.Unlock()
	if !force {
		s.iconWaiting.Store(false)
	}
	c, cancel := context.WithTimeout(s.ctx, iconWait)
	defer cancel()
	s.mu.Lock()
	loader, frame := s.loader, s.mainFrame
	failed := s.page.Error != nil
	s.mu.Unlock()
	if failed {
		return
	}
	res, err := chromedp.Call(c, cdpruntime.Evaluate, cdpruntime.EvaluateParams{Expression: iconLinksJS, ReturnByValue: new(true)})
	if err != nil || res.Result == nil {
		return
	}
	var links []string
	if json.Unmarshal(res.Result.Value, &links) != nil {
		return
	}
	from := strings.Join(links, "\n")
	if !force && from == s.iconFrom {
		return
	}
	var icon dservice.BrowserIcon
	for _, link := range links {
		if got, ok := dservice.NewBrowserIcon(s.loadIcon(c, frame, link)); ok {
			icon = got
			break
		}
	}
	s.mu.Lock()
	if s.loader != loader {
		s.mu.Unlock()
		return // the tab moved on; its new page looks up its own
	}
	s.iconFrom = from
	same := s.icon.ID == icon.ID
	s.icon = icon
	s.mu.Unlock()
	if !same {
		s.pageChanged()
	}
}

// loadIcon reads one icon address the way the page would: with its profile's
// proxy, cookies, and cache. nil when it does not load.
func (s *Session) loadIcon(ctx context.Context, frame cdp.FrameID, link string) []byte {
	if strings.HasPrefix(link, "data:") {
		return decodeDataURL(link)
	}
	if !strings.HasPrefix(link, "http://") && !strings.HasPrefix(link, "https://") {
		return nil
	}
	res, err := chromedp.Call(ctx, network.LoadNetworkResource, network.LoadNetworkResourceParams{
		FrameID: frame, URL: link, Options: &network.LoadNetworkResourceOptions{IncludeCredentials: true}})
	if err != nil || res.Resource == nil || res.Resource.Stream == "" {
		return nil
	}
	stream := res.Resource.Stream
	defer func() { _, _ = chromedp.Call(ctx, cdpio.Close, cdpio.CloseParams{Handle: stream}) }()
	if !res.Resource.Success || res.Resource.HTTPStatusCode != http.StatusOK {
		return nil
	}
	var data []byte
	for len(data) <= dservice.MaxBrowserIconBytes {
		part, err := chromedp.Call(ctx, cdpio.Read, cdpio.ReadParams{Handle: stream, Size: 64 << 10})
		if err != nil {
			return nil
		}
		data = append(data, part.Data...)
		if part.EOF {
			return data
		}
	}
	return nil
}

// decodeDataURL returns a data: address's bytes, nil when it is malformed or
// longer than an icon may be.
func decodeDataURL(link string) []byte {
	if len(link) > 2*dservice.MaxBrowserIconBytes {
		return nil
	}
	head, body, ok := strings.Cut(strings.TrimPrefix(link, "data:"), ",")
	if !ok {
		return nil
	}
	body, err := url.PathUnescape(body)
	if err != nil {
		return nil
	}
	if !strings.HasSuffix(strings.ToLower(head), ";base64") {
		return []byte(body)
	}
	data, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		return nil
	}
	return data
}

// sameOrigin reports whether two addresses belong to one site's origin.
func sameOrigin(a, b string) bool {
	x, errA := url.Parse(a)
	y, errB := url.Parse(b)
	return errA == nil && errB == nil && x.Scheme == y.Scheme && x.Host == y.Host
}
