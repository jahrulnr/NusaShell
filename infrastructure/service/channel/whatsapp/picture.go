package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

const (
	// maxProfilePicture bounds one profile-picture download. The picture
	// URL is fetched with plain HTTP, so the cap stays far below the
	// channel file limit.
	maxProfilePicture = 5 << 20
	// pictureTimeout bounds the plain-HTTP fetch of the picture URL.
	pictureTimeout = 30 * time.Second
)

// profilePictureHTTP is the plain-HTTP client for picture URLs; the
// request context carries the timeout. A fake-redirected channel fetches
// through its own client instead, so no test process reaches real
// WhatsApp media hosts.
var profilePictureHTTP = &http.Client{}

// PictureFile downloads a chat's profile picture — a user's, a LID's, or
// a group's — through the running connection and returns it as a channel
// file. The signed URL WhatsApp answers is used for one GET and never
// leaves the process: it is not returned, logged, or persisted.
func (c *Channel) PictureFile(ctx context.Context, chat string, full bool) (dservice.ChannelFile, error) {
	return c.pictureFile(ctx, c.lookup(), chat, full)
}

// pictureFile is the PictureFile lookup itself, split out so tests can
// drive it with a fake client; the fetch still rides this Channel so the
// fake-server redirect applies.
func (c *Channel) pictureFile(ctx context.Context, lc lookupClient, chat string, full bool) (dservice.ChannelFile, error) {
	raw := strings.TrimSpace(chat)
	jid, err := types.ParseJID(raw)
	if err != nil || jid.IsEmpty() || jid.User == "" || strings.Count(raw, "@") != 1 {
		return dservice.ChannelFile{}, apperror.New(400, "chat must be a WhatsApp JID (…@s.whatsapp.net, …@lid, or …@g.us)", err)
	}
	switch jid.Server {
	case types.DefaultUserServer, types.HiddenUserServer, types.GroupServer:
	default:
		return dservice.ChannelFile{}, apperror.New(400, "chat must be a WhatsApp JID (…@s.whatsapp.net, …@lid, or …@g.us)", nil)
	}
	jid = jid.ToNonAD()
	if lc == nil || !lc.IsLoggedIn() {
		return dservice.ChannelFile{}, apperror.New(503, "WhatsApp is not connected", nil)
	}
	params := &whatsmeow.GetProfilePictureParams{Preview: !full}
	info, err := lc.GetProfilePictureInfo(ctx, jid, params)
	// A community's picture answers 401 to the plain query; only a group
	// JID gets one GetGroupInfo look to confirm IsParent before the single
	// IsCommunity retry — never inferred from the JID's shape.
	if errors.Is(err, whatsmeow.ErrProfilePictureUnauthorized) && jid.Server == types.GroupServer {
		if gi, gerr := lc.GetGroupInfo(ctx, jid); gerr == nil && gi != nil && gi.IsParent {
			params.IsCommunity = true
			info, err = lc.GetProfilePictureInfo(ctx, jid, params)
		}
	}
	if err != nil {
		switch {
		case errors.Is(err, whatsmeow.ErrProfilePictureNotSet):
			return dservice.ChannelFile{}, apperror.New(404, "no profile picture set", err)
		case errors.Is(err, whatsmeow.ErrProfilePictureUnauthorized):
			return dservice.ChannelFile{}, apperror.New(403, "the profile picture is hidden by privacy settings", err)
		default:
			return dservice.ChannelFile{}, apperror.New(502, "could not get the profile picture from WhatsApp", err)
		}
	}
	if info == nil {
		// whatsmeow answers nil,nil only for an ExistingID/304
		// not-modified, which this flow never sends — an incomplete
		// upstream answer, not "no picture".
		return dservice.ChannelFile{}, apperror.New(502, "could not get the profile picture from WhatsApp", nil)
	}
	if info.URL == "" {
		return dservice.ChannelFile{}, apperror.New(502, "WhatsApp returned no picture URL", nil)
	}
	data, mediaType, err := c.fetchPicture(ctx, info.URL)
	if err != nil {
		return dservice.ChannelFile{}, err
	}
	name := "avatar-" + jid.User
	if full {
		name += "-full"
	}
	return dservice.ChannelFile{Name: name + extensionFor(mediaType, ".jpg"), MediaType: mediaType, Data: data}, nil
}

// fetchPicture GETs the picture URL as ordinary HTTP and maps the answer
// to a bounded byte slice. The 5 MiB cap is checked on Content-Length
// before the body is read and again on the read itself, which is capped
// one byte past the limit. net/http errors quote the request URL, and the
// URL is signed — fetch failures therefore carry no cause, so nothing
// URL-bearing can reach a log through the error chain.
func (c *Channel) fetchPicture(ctx context.Context, rawURL string) ([]byte, string, error) {
	fetchCtx, cancel := context.WithTimeout(ctx, pictureTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", apperror.New(502, "could not download the profile picture", nil)
	}
	client := profilePictureHTTP
	if c.fake.Addr != "" {
		client = c.fake.httpClient()
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", apperror.New(502, "could not download the profile picture", nil)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", apperror.New(502, "could not download the profile picture", fmt.Errorf("the picture URL answered %d", resp.StatusCode))
	}
	if resp.ContentLength > maxProfilePicture {
		return nil, "", apperror.New(413, "the profile picture is larger than 5 MB", nil)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxProfilePicture+1))
	if err != nil {
		return nil, "", apperror.New(502, "could not download the profile picture", nil)
	}
	if len(data) > maxProfilePicture {
		return nil, "", apperror.New(413, "the profile picture is larger than 5 MB", nil)
	}
	return data, declaredMediaType(resp.Header.Get("Content-Type"), "", data), nil
}
