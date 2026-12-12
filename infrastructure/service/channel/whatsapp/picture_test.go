package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// fakeLookup scripts the IQ lookups PictureFile and GroupJSON make and
// records every call, so tests see the params WhatsApp would get.
type fakeLookup struct {
	loggedIn   bool
	groupInfo  *types.GroupInfo
	groupErr   error
	picFn      func(jid types.JID, params *whatsmeow.GetProfilePictureParams) (*types.ProfilePictureInfo, error)
	groupCalls int
	picCalls   []picCall
}

type picCall struct {
	jid    types.JID
	params whatsmeow.GetProfilePictureParams
}

func (f *fakeLookup) IsLoggedIn() bool { return f.loggedIn }

func (f *fakeLookup) GetGroupInfo(_ context.Context, jid types.JID) (*types.GroupInfo, error) {
	f.groupCalls++
	return f.groupInfo, f.groupErr
}

func (f *fakeLookup) GetProfilePictureInfo(_ context.Context, jid types.JID, params *whatsmeow.GetProfilePictureParams) (*types.ProfilePictureInfo, error) {
	f.picCalls = append(f.picCalls, picCall{jid: jid, params: *params})
	if f.picFn != nil {
		return f.picFn(jid, params)
	}
	return nil, errors.New("no picture scripted")
}

// testLookupChannel is a Channel with no live client; the lookup tests
// pass their fake through pictureFile's lc argument, the same value
// PictureFile gets from the connected client in production.
func testLookupChannel() *Channel {
	return New("", "test", nil, nil, FakeServer{}, nil)
}

func pictureServer(t *testing.T, body []byte, contentType string, extra func(http.ResponseWriter)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		if extra != nil {
			extra(w)
		}
		_, _ = w.Write(body)
	}))
}

func TestPictureFilePreviewFullAndJIDForms(t *testing.T) {
	ctx := context.Background()
	body := []byte("jpegbytes")
	srv := pictureServer(t, body, "image/jpeg", nil)
	defer srv.Close()
	info := &types.ProfilePictureInfo{URL: srv.URL + "/p.jpg", ID: "p1", Type: "preview"}
	lc := &fakeLookup{loggedIn: true, picFn: func(types.JID, *whatsmeow.GetProfilePictureParams) (*types.ProfilePictureInfo, error) {
		return info, nil
	}}
	c := testLookupChannel()

	for _, chat := range []string{"628123@s.whatsapp.net", "628999@lid", "120363@g.us"} {
		f, err := c.pictureFile(ctx, lc, chat, false)
		if err != nil {
			t.Fatalf("%s: %v", chat, err)
		}
		if string(f.Data) != string(body) || f.MediaType != "image/jpeg" || f.Name != "avatar-"+strings.Split(chat, "@")[0]+".jpg" {
			t.Fatalf("%s file = %+v", chat, f)
		}
	}
	last := lc.picCalls[len(lc.picCalls)-1]
	if last.params.Preview != true || last.params.ExistingID != "" || last.params.IsCommunity {
		t.Fatalf("preview params = %+v", last.params)
	}

	f, err := c.pictureFile(ctx, lc, "628123@s.whatsapp.net", true)
	if err != nil {
		t.Fatal(err)
	}
	full := lc.picCalls[len(lc.picCalls)-1]
	if full.params.Preview != false || full.params.ExistingID != "" {
		t.Fatalf("full params = %+v", full.params)
	}
	if f.Name != "avatar-628123-full.jpg" {
		t.Fatalf("full name = %q", f.Name)
	}
	if lc.picCalls[0].jid.Server != types.DefaultUserServer || lc.picCalls[1].jid.Server != types.HiddenUserServer || lc.picCalls[2].jid.Server != types.GroupServer {
		t.Fatalf("jids = %+v", lc.picCalls)
	}
	if lc.groupCalls != 0 {
		t.Fatal("a plain picture lookup must not call GetGroupInfo")
	}
}

func TestPictureFileJIDValidation(t *testing.T) {
	lc := &fakeLookup{loggedIn: true}
	for _, chat := range []string{"", "not-a-jid", "6281@broadcast", "6281@newsletter", "a@b@ifuba", "@g.us", "120363@status"} {
		if _, err := testLookupChannel().pictureFile(context.Background(), lc, chat, false); apperror.As(err).StatusCode() != 400 {
			t.Fatalf("%q status = %d err = %v", chat, apperror.As(err).StatusCode(), err)
		}
	}
}

func TestPictureFileConnectionGate(t *testing.T) {
	ctx := context.Background()
	if _, err := New("", "test", nil, nil, FakeServer{}, nil).PictureFile(ctx, "6281@s.whatsapp.net", false); apperror.As(err).StatusCode() != 503 {
		t.Fatalf("no client status = %d", apperror.As(err).StatusCode())
	}
	lc := &fakeLookup{loggedIn: false}
	if _, err := testLookupChannel().pictureFile(ctx, lc, "6281@s.whatsapp.net", false); apperror.As(err).StatusCode() != 503 {
		t.Fatalf("logged-out status = %d", apperror.As(err).StatusCode())
	}
	if len(lc.picCalls) != 0 {
		t.Fatal("a disconnected channel must not query WhatsApp")
	}
}

func TestPictureFileWhatsAppErrors(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name    string
		jid     string
		picErr  error
		group   *types.GroupInfo
		groupEr error
		want    int
		pics    int
		groups  int
	}{
		{"not set", "6281@s.whatsapp.net", whatsmeow.ErrProfilePictureNotSet, nil, nil, 404, 1, 0},
		{"not set wrapped", "6281@s.whatsapp.net", fmt.Errorf("iq: %w", whatsmeow.ErrProfilePictureNotSet), nil, nil, 404, 1, 0},
		{"hidden user", "6281@s.whatsapp.net", whatsmeow.ErrProfilePictureUnauthorized, nil, nil, 403, 1, 0},
		{"hidden lid", "628999@lid", whatsmeow.ErrProfilePictureUnauthorized, nil, nil, 403, 1, 0},
		{"upstream", "6281@s.whatsapp.net", errors.New("iq timeout"), nil, nil, 502, 1, 0},
		{"group hidden, not parent", "120363@g.us", whatsmeow.ErrProfilePictureUnauthorized, &types.GroupInfo{}, nil, 403, 1, 1},
		{"group hidden, info fails", "120363@g.us", whatsmeow.ErrProfilePictureUnauthorized, nil, errors.New("group gone"), 403, 1, 1},
	}
	for _, tc := range cases {
		lc := &fakeLookup{loggedIn: true, groupInfo: tc.group, groupErr: tc.groupEr,
			picFn: func(types.JID, *whatsmeow.GetProfilePictureParams) (*types.ProfilePictureInfo, error) {
				return nil, tc.picErr
			}}
		_, err := testLookupChannel().pictureFile(ctx, lc, tc.jid, false)
		if apperror.As(err).StatusCode() != tc.want {
			t.Fatalf("%s: status = %d err = %v, want %d", tc.name, apperror.As(err).StatusCode(), err, tc.want)
		}
		if len(lc.picCalls) != tc.pics || lc.groupCalls != tc.groups {
			t.Fatalf("%s: pic calls %d groups %d, want %d/%d", tc.name, len(lc.picCalls), lc.groupCalls, tc.pics, tc.groups)
		}
	}
}

// A community's picture answers 401 to the plain query; the retry with
// IsCommunity happens only after GetGroupInfo confirms IsParent, keeps
// the Preview choice, and sends no ExistingID. A second 401 stays 403.
func TestPictureFileCommunityRetry(t *testing.T) {
	ctx := context.Background()
	srv := pictureServer(t, []byte("commimg"), "image/jpeg", nil)
	defer srv.Close()
	lc := &fakeLookup{loggedIn: true,
		groupInfo: &types.GroupInfo{GroupParent: types.GroupParent{IsParent: true}},
		picFn: func(_ types.JID, params *whatsmeow.GetProfilePictureParams) (*types.ProfilePictureInfo, error) {
			if !params.IsCommunity {
				return nil, whatsmeow.ErrProfilePictureUnauthorized
			}
			return &types.ProfilePictureInfo{URL: srv.URL + "/c.jpg", ID: "c1", Type: "image"}, nil
		}}
	f, err := testLookupChannel().pictureFile(ctx, lc, "120363@g.us", true)
	if err != nil {
		t.Fatal(err)
	}
	if string(f.Data) != "commimg" || f.Name != "avatar-120363-full.jpg" {
		t.Fatalf("file = %+v", f)
	}
	if len(lc.picCalls) != 2 || lc.groupCalls != 1 {
		t.Fatalf("calls = %d pics %d groups", len(lc.picCalls), lc.groupCalls)
	}
	first, second := lc.picCalls[0].params, lc.picCalls[1].params
	if first.IsCommunity || !second.IsCommunity {
		t.Fatalf("community flags = %+v then %+v", first, second)
	}
	if first.Preview != false || second.Preview != false || first.ExistingID != "" || second.ExistingID != "" {
		t.Fatalf("params = %+v then %+v", first, second)
	}

	// A second unauthorized stays 403 — no third attempt.
	lc2 := &fakeLookup{loggedIn: true,
		groupInfo: &types.GroupInfo{GroupParent: types.GroupParent{IsParent: true}},
		picFn: func(types.JID, *whatsmeow.GetProfilePictureParams) (*types.ProfilePictureInfo, error) {
			return nil, whatsmeow.ErrProfilePictureUnauthorized
		}}
	if _, err := testLookupChannel().pictureFile(ctx, lc2, "120363@g.us", false); apperror.As(err).StatusCode() != 403 {
		t.Fatalf("second unauthorized status = %d", apperror.As(err).StatusCode())
	}
	if len(lc2.picCalls) != 2 || lc2.groupCalls != 1 {
		t.Fatalf("retry calls = %d pics %d groups", len(lc2.picCalls), lc2.groupCalls)
	}
}

func TestPictureFileInfoEdges(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		info *types.ProfilePictureInfo
		want int
	}{
		{"nil info", nil, 502},
		{"empty url", &types.ProfilePictureInfo{ID: "p"}, 502},
	} {
		lc := &fakeLookup{loggedIn: true, picFn: func(types.JID, *whatsmeow.GetProfilePictureParams) (*types.ProfilePictureInfo, error) {
			return tc.info, nil
		}}
		if _, err := testLookupChannel().pictureFile(ctx, lc, "6281@s.whatsapp.net", false); apperror.As(err).StatusCode() != tc.want {
			t.Fatalf("%s: status = %d err = %v", tc.name, apperror.As(err).StatusCode(), err)
		}
	}
}

func TestPictureFileDownloadMapping(t *testing.T) {
	ctx := context.Background()
	info := func(url string) *fakeLookup {
		return &fakeLookup{loggedIn: true, picFn: func(types.JID, *whatsmeow.GetProfilePictureParams) (*types.ProfilePictureInfo, error) {
			return &types.ProfilePictureInfo{URL: url, ID: "p", Type: "preview"}, nil
		}}
	}

	// Content-Length over the cap is refused before the body is read.
	big := pictureServer(t, []byte("x"), "image/jpeg", func(w http.ResponseWriter) {
		w.Header().Set("Content-Length", strconv.Itoa(maxProfilePicture+1))
	})
	defer big.Close()
	if _, err := testLookupChannel().pictureFile(ctx, info(big.URL), "6281@s.whatsapp.net", false); apperror.As(err).StatusCode() != 413 {
		t.Fatalf("content-length status = %d err = %v", apperror.As(err).StatusCode(), err)
	}

	// A streamed body past the cap is refused too.
	chunk := make([]byte, 1<<20)
	stream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		for i := 0; i <= maxProfilePicture>>20; i++ {
			_, _ = w.Write(chunk)
		}
	}))
	defer stream.Close()
	if _, err := testLookupChannel().pictureFile(ctx, info(stream.URL), "6281@s.whatsapp.net", false); apperror.As(err).StatusCode() != 413 {
		t.Fatalf("streamed status = %d err = %v", apperror.As(err).StatusCode(), err)
	}

	// A non-200 answer and an unreachable host are upstream failures.
	deny := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	defer deny.Close()
	for _, tc := range []struct {
		name string
		url  string
	}{
		{"not found upstream", "http://127.0.0.1:1/p.jpg"},
		{"non-200", deny.URL},
	} {
		if _, err := testLookupChannel().pictureFile(ctx, info(tc.url), "6281@s.whatsapp.net", false); apperror.As(err).StatusCode() != 502 {
			t.Fatalf("%s: status = %d err = %v", tc.name, apperror.As(err).StatusCode(), err)
		}
	}

	// A cancelled request context fails the fetch as upstream too.
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := testLookupChannel().pictureFile(cancelCtx, info(stream.URL), "6281@s.whatsapp.net", false); apperror.As(err).StatusCode() != 502 {
		t.Fatalf("cancelled status = %d", apperror.As(err).StatusCode())
	}
}

// net/http errors quote the request URL, and the picture URL is signed —
// a fetch failure must not carry it into the error chain that gets logged.
func TestPictureFileFetchFailureHidesSignedURL(t *testing.T) {
	ctx := context.Background()
	for _, u := range []string{
		"http://127.0.0.1:1/avatar?token=signed-secret-123", // dial failure quotes the URL
		"http://bad host/x?token=signed-secret-123",         // request build failure quotes it too
	} {
		lc := &fakeLookup{loggedIn: true, picFn: func(types.JID, *whatsmeow.GetProfilePictureParams) (*types.ProfilePictureInfo, error) {
			return &types.ProfilePictureInfo{URL: u, ID: "p", Type: "preview"}, nil
		}}
		_, err := testLookupChannel().pictureFile(ctx, lc, "6281@s.whatsapp.net", false)
		if apperror.As(err).StatusCode() != 502 {
			t.Fatalf("%q: status = %d err = %v", u, apperror.As(err).StatusCode(), err)
		}
		for e := err; e != nil; e = errors.Unwrap(e) {
			if strings.Contains(e.Error(), "signed-secret-123") {
				t.Fatalf("%q: error chain leaks the signed URL: %v", u, e)
			}
		}
	}
}

// In fake mode the picture fetch rides the fake's redirect client, so the
// process still cannot reach a real WhatsApp media host.
func TestFetchPictureUsesFakeRedirect(t *testing.T) {
	orig := whatsmeow.WACertPubKey
	t.Cleanup(func() { whatsmeow.WACertPubKey = orig })
	srv := pictureServer(t, []byte("fakeimg"), "image/webp", nil)
	defer srv.Close()
	c := New("", "test", nil, nil, FakeServer{Addr: srv.Listener.Addr().String()}, nil)
	data, mediaType, err := c.fetchPicture(t.Context(), "https://mmg.whatsapp.net/fake/path")
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "fakeimg" || mediaType != "image/webp" {
		t.Fatalf("data %q type %q", data, mediaType)
	}
}

func TestPictureFileNameAndType(t *testing.T) {
	ctx := context.Background()
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 32)...)
	srv := pictureServer(t, png, "", nil) // no Content-Type: sniffed from bytes
	defer srv.Close()
	lc := &fakeLookup{loggedIn: true, picFn: func(types.JID, *whatsmeow.GetProfilePictureParams) (*types.ProfilePictureInfo, error) {
		return &types.ProfilePictureInfo{URL: srv.URL + "/p", ID: "p", Type: "image"}, nil
	}}
	f, err := testLookupChannel().pictureFile(ctx, lc, "628999@lid", false)
	if err != nil {
		t.Fatal(err)
	}
	if f.MediaType != "image/png" || f.Name != "avatar-628999.png" {
		t.Fatalf("file = %+v", f)
	}
}
