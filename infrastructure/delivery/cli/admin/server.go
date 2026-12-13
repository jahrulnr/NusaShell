package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	appauth "github.com/jahrulnr/nusashell/application/auth"
	httpauth "github.com/jahrulnr/nusashell/infrastructure/delivery/http/auth"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	repoauth "github.com/jahrulnr/nusashell/infrastructure/repository/auth"
	"github.com/jahrulnr/nusashell/infrastructure/repository/storagelease"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/infrastructure/service/password"
	"github.com/jahrulnr/nusashell/migration"
)

// EnvAddr names the host:port of the running server. `serve` sets it for
// its children (agents, shells), so commands they run reach the same
// server whatever --port it was given.
const EnvAddr = "NUSASHELL_ADDR"

// cliSessionTTL bounds the session a command opens on the server.
const cliSessionTTL = 5 * time.Minute

// serverClient calls the running server's HTTP API for commands that
// need its live state (a channel's connection). When the server asks for
// a login, it opens a short session in the application database — whoever
// runs this binary against that database is the owner — and ends it on
// close.
type serverClient struct {
	base  string
	token string
	csrf  string
	end   func()
	http  *http.Client
}

// noServerError marks the dial failure that means no server is listening at
// all. Its message stays the owner-facing one server-backed commands have
// always printed; the type lets optional callers treat "no server" as a
// state instead of matching that sentence.
type noServerError struct {
	addr string
}

func (e *noServerError) Error() string {
	return fmt.Sprintf("no %s server answers at %s — start it with `%s serve`, or pass --addr", ProductName, e.addr, CLIName)
}

// dialServer finds the server: addr when given, else $NUSASHELL_ADDR,
// else the configured port on a loopback name the server accepts.
func dialServer(ctx context.Context, addr string) (*serverClient, error) {
	cfg, _, err := LoadConfig(false)
	if err != nil {
		return nil, err
	}
	if addr == "" {
		addr = os.Getenv(EnvAddr)
	}
	if addr == "" {
		srv := cfg.Server
		srv.Normalize()
		addr = srv.LocalAuthority(srv.Port)
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("server address %q: want HOST:PORT", addr)
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	s := &serverClient{base: "http://" + net.JoinHostPort(host, port), end: func() {}, http: &http.Client{}}
	var status struct {
		Required bool `json:"required"`
	}
	if err := s.call(ctx, http.MethodGet, "/api/auth/status", nil, nil, &status); err != nil {
		if _, ok := errors.AsType[*net.OpError](err); ok {
			return nil, &noServerError{addr: addr}
		}
		return nil, err
	}
	if !status.Required {
		return s, nil
	}
	lease, err := AcquireStorageLease(&cfg, storagelease.RoleStorageCLI)
	if err != nil {
		return nil, err
	}
	db, err := store.Open(ctx, filepath.Join(cfg.Storage.Dir, "nusashell.db"), migration.Files)
	if err != nil {
		_ = lease.Close()
		return nil, err
	}
	auth, err := appauth.New(repoauth.New(db), password.Bcrypt{}, enum.AuthModeOn, false)
	if err == nil {
		s.token, s.csrf, err = auth.LocalSession(ctx, cliSessionTTL)
	}
	if err != nil {
		db.Close()
		_ = lease.Close()
		return nil, err
	}
	s.end = func() {
		_ = auth.Logout(context.Background(), s.token)
		db.Close()
		_ = lease.Close()
	}
	return s, nil
}

func (s *serverClient) close() { s.end() }

// request builds one server request with the client's origin and auth.
func (s *serverClient) request(ctx context.Context, method, path string, query url.Values, body []byte) (*http.Request, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := s.newRequest(ctx, method, path, query, rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

// requestStream builds one request whose body is an arbitrary reader —
// the restore upload streams the archive file and must never buffer it.
// The caller sets ContentLength and the content type itself.
func (s *serverClient) requestStream(ctx context.Context, method, path string, query url.Values, body io.Reader, length int64, contentType string) (*http.Request, error) {
	req, err := s.newRequest(ctx, method, path, query, body)
	if err != nil {
		return nil, err
	}
	req.ContentLength = length
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	return req, nil
}

// newRequest is the shared request skeleton: URL, origin, and the
// client's session credentials.
func (s *serverClient) newRequest(ctx context.Context, method, path string, query url.Values, body io.Reader) (*http.Request, error) {
	u := s.base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	// The server refuses unsafe methods from another origin; this command
	// is a same-origin caller.
	req.Header.Set("Origin", s.base)
	if s.token != "" {
		req.AddCookie(&http.Cookie{Name: httpauth.CookieName, Value: s.token})
		req.Header.Set(httpauth.CSRFHeader, s.csrf)
	}
	return req, nil
}

func responseError(method, path string, status string, raw []byte) error {
	var p struct {
		Detail string `json:"detail"`
	}
	if json.Unmarshal(raw, &p) == nil && p.Detail != "" {
		return errors.New(p.Detail)
	}
	return fmt.Errorf("%s %s: %s", method, path, status)
}

// call sends one request. body, when not nil, goes as JSON; a 2xx answer
// decodes into out (or is copied when out is a *[]byte). Any other answer
// becomes an error carrying the server's detail.
func (s *serverClient) call(ctx context.Context, method, path string, query url.Values, body []byte, out any) error {
	req, err := s.request(ctx, method, path, query, body)
	if err != nil {
		return err
	}
	return s.send(req, method, path, out)
}

// send transmits a built request and decodes a 2xx answer into out (or
// copies it when out is a *[]byte). Any other answer becomes an error
// carrying the server's detail.
func (s *serverClient) send(req *http.Request, method, path string, out any) error {
	resp, err := s.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return responseError(method, path, resp.Status, raw)
	}
	switch o := out.(type) {
	case nil:
		return nil
	case *[]byte:
		*o = raw
		return nil
	default:
		return json.Unmarshal(raw, out)
	}
}

// fetch GETs path and answers the raw body with its headers; a non-2xx
// answer is the same error call returns.
func (s *serverClient) fetch(ctx context.Context, path string, query url.Values) ([]byte, http.Header, error) {
	req, err := s.request(ctx, http.MethodGet, path, query, nil)
	if err != nil {
		return nil, nil, err
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, nil, responseError(http.MethodGet, path, resp.Status, raw)
	}
	return raw, resp.Header, nil
}
