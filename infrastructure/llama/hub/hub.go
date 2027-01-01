// Package hub reads the public Hugging Face catalog: a search for GGUF
// repositories, one repository's files with their checksums, and where each
// file is downloaded from. It sends no account and no personal detail.
package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// DefaultEndpoint is the public site. HF_ENDPOINT, the variable Hugging
// Face's own tools read, points at a mirror instead.
const DefaultEndpoint = "https://huggingface.co"

const pageSize = 20

// Hub is the catalog client.
type Hub struct {
	endpoint string
	client   *http.Client
}

var _ dservice.LlamaHub = (*Hub)(nil)

// New builds the client. endpoint "" means HF_ENDPOINT, else the public site.
func New(endpoint string) *Hub {
	if endpoint == "" {
		endpoint = os.Getenv("HF_ENDPOINT")
	}
	if u, err := url.Parse(endpoint); endpoint == "" || err != nil || u.Host == "" {
		endpoint = DefaultEndpoint
	}
	return &Hub{endpoint: strings.TrimRight(endpoint, "/"), client: &http.Client{Timeout: 25 * time.Second}}
}

// FileURL is where one file is downloaded from.
func (h *Hub) FileURL(repo, revision, name string) string {
	if revision == "" {
		revision = "main"
	}
	parts := strings.Split(name, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return h.endpoint + "/" + repo + "/resolve/" + url.PathEscape(revision) + "/" + strings.Join(parts, "/")
}

type wireRepo struct {
	ID           string          `json:"id"`
	SHA          string          `json:"sha"`
	Gated        json.RawMessage `json:"gated"` // false, "auto", or "manual"
	PipelineTag  string          `json:"pipeline_tag"`
	Tags         []string        `json:"tags"`
	Downloads    int64           `json:"downloads"`
	Likes        int64           `json:"likes"`
	LastModified time.Time       `json:"lastModified"`
	GGUF         struct {
		Total         int64  `json:"total"`
		Architecture  string `json:"architecture"`
		ContextLength int    `json:"context_length"`
	} `json:"gguf"`
	Siblings []struct {
		Name string `json:"rfilename"`
		Size int64  `json:"size"`
		LFS  struct {
			SHA256 string `json:"sha256"`
			Size   int64  `json:"size"`
		} `json:"lfs"`
	} `json:"siblings"`
}

func (w wireRepo) repo() dservice.LlamaRepo {
	r := dservice.LlamaRepo{
		ID: w.ID, Revision: w.SHA, Pipeline: w.PipelineTag, Tags: w.Tags,
		Downloads: w.Downloads, Likes: w.Likes, UpdatedAt: w.LastModified,
		Architecture: w.GGUF.Architecture, Context: w.GGUF.ContextLength, Parameters: w.GGUF.Total,
		Gated: len(w.Gated) > 0 && string(w.Gated) != "false" && string(w.Gated) != "null",
	}
	for _, t := range w.Tags {
		if l, ok := strings.CutPrefix(t, "license:"); ok {
			r.Licence = l
			break
		}
	}
	for _, s := range w.Siblings {
		size := s.Size
		if s.LFS.Size > 0 {
			size = s.LFS.Size
		}
		r.Files = append(r.Files, dservice.LlamaRepoFile{Name: s.Name, Size: size, SHA256: s.LFS.SHA256})
	}
	return r
}

// searchFor turns a tab into the site's own filters. Embedding and rerank
// repositories are often published without a task label, so an empty search
// there looks for the word in the name.
func searchFor(s dservice.LlamaSearch) url.Values {
	q := url.Values{"filter": {"gguf"}}
	query := strings.TrimSpace(s.Query)
	switch s.Kind {
	case dservice.LlamaEmbedding:
		if query == "" {
			query = "embed"
		}
	case dservice.LlamaRerank:
		if query == "" {
			query = "rerank"
		}
	case dservice.LlamaDecision:
		q["filter"] = []string{"gguf,decision-model"}
	case dservice.LlamaTTS:
		q.Set("pipeline_tag", "text-to-speech")
	case dservice.LlamaSTT:
		q.Set("pipeline_tag", "automatic-speech-recognition")
	}
	if query != "" {
		q.Set("search", query)
	}
	return q
}

// otherWork lists the task labels that say a repository is not a model to
// chat with, so the text tab does not offer them.
var otherWork = []string{
	"feature-extraction", "sentence-similarity", "text-ranking", "text-to-speech", "text-to-audio",
	"automatic-speech-recognition", "text-to-image", "image-to-image", "text-to-video", "image-to-video",
	"fill-mask", "token-classification", "text-classification", "zero-shot-classification", "audio-to-audio",
	"video-to-video", "image-to-3d", "text-to-3d", "text-to-music",
}

func fits(kind dservice.LlamaKind, r dservice.LlamaRepo) bool {
	switch kind {
	case dservice.LlamaLLM:
		return !slices.Contains(otherWork, r.Pipeline) && !slices.Contains(r.Tags, "decision-model")
	case dservice.LlamaEmbedding:
		// A reranker is named after an embedding model often enough.
		return r.Pipeline != "text-ranking" && !strings.Contains(strings.ToLower(r.ID), "rerank")
	}
	return true
}

// Search answers one page, most downloaded first. next continues it.
func (h *Hub) Search(ctx context.Context, s dservice.LlamaSearch) ([]dservice.LlamaRepo, string, error) {
	q := searchFor(s)
	q.Set("sort", "downloads")
	q.Set("direction", "-1")
	q.Set("limit", strconv.Itoa(pageSize))
	for _, field := range []string{"sha", "gated", "pipeline_tag", "tags", "downloads", "likes", "lastModified", "gguf"} {
		q.Add("expand[]", field)
	}
	if s.Cursor != "" {
		q.Set("cursor", s.Cursor)
	}
	var list []wireRepo
	header, err := h.get(ctx, "/api/models?"+q.Encode(), &list)
	if err != nil {
		return nil, "", err
	}
	out := make([]dservice.LlamaRepo, 0, len(list))
	for _, w := range list {
		if r := w.repo(); fits(s.Kind, r) {
			out = append(out, r)
		}
	}
	return out, nextCursor(header.Get("Link")), nil
}

var nextLink = regexp.MustCompile(`<([^>]+)>;\s*rel="next"`)

func nextCursor(link string) string {
	m := nextLink.FindStringSubmatch(link)
	if m == nil {
		return ""
	}
	u, err := url.Parse(m[1])
	if err != nil {
		return ""
	}
	return u.Query().Get("cursor")
}

// Repo reads one repository with every file's size and checksum.
func (h *Hub) Repo(ctx context.Context, id string) (dservice.LlamaRepo, error) {
	owner, name, ok := strings.Cut(id, "/")
	if !ok {
		return dservice.LlamaRepo{}, apperror.New(400, "a repository is named owner/name", nil)
	}
	var w wireRepo
	if _, err := h.get(ctx, "/api/models/"+url.PathEscape(owner)+"/"+url.PathEscape(name)+"?blobs=true", &w); err != nil {
		return dservice.LlamaRepo{}, err
	}
	return w.repo(), nil
}

// get reads one JSON answer. Every failure says what the owner can do.
func (h *Hub) get(ctx context.Context, path string, out any) (http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.endpoint+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := h.client.Do(req)
	if err != nil {
		if ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled) {
			return nil, ctx.Err()
		}
		return nil, apperror.NewCoded(502, "hugging_face_unreachable", "Hugging Face could not be reached. Check this computer's internet connection, then try again.", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		// The catalog itself is open; it answers 401 for a repository that
		// was deleted or made private, so its existence stays hidden.
		return nil, StatusProblem(http.StatusNotFound, "")
	}
	if resp.StatusCode/100 != 2 {
		return nil, StatusProblem(resp.StatusCode, resp.Header.Get("Retry-After"))
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(out); err != nil {
		return nil, apperror.NewCoded(502, "hugging_face_answer", "Hugging Face sent an answer that could not be read. Try again in a moment.", err)
	}
	return resp.Header, nil
}

// StatusProblem puts one of the site's refusals into words.
func StatusProblem(code int, retryAfter string) error {
	cause := fmt.Errorf("hugging face answered %d", code)
	switch code {
	case http.StatusUnauthorized, http.StatusForbidden:
		return apperror.NewCoded(403, "model_gated", "This model is not open to everyone. Its owner asks you to sign in to Hugging Face and accept terms first, which NusaShell cannot do. Choose another model.", cause)
	case http.StatusNotFound, http.StatusGone:
		return apperror.NewCoded(404, "model_gone", "This model is not on Hugging Face, or it is private.", cause)
	case http.StatusTooManyRequests:
		msg := "Hugging Face is limiting requests from this network. Try again in a few minutes."
		if s, err := strconv.Atoi(retryAfter); err == nil && s > 0 && s < 3600 {
			msg = fmt.Sprintf("Hugging Face is limiting requests from this network. Try again in %d minutes.", s/60+1)
		}
		return apperror.NewCoded(429, "hugging_face_busy", msg, cause)
	}
	return apperror.NewCoded(502, "hugging_face_failed", "Hugging Face could not answer right now. Try again in a moment.", cause)
}
