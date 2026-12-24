package media

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"

	appmedia "github.com/jahrulnr/nusashell/application/media"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

const (
	MaxImageBytes  = 10 << 20
	MaxAudioBytes  = 50 << 20
	MaxVideoBytes  = 100 << 20
	maxJSONBytes   = 1 << 20
	multipartSlack = 1 << 20
)

// fileBody counts a multipart body's bytes so per-kind framing limits also
// apply when the client streams without Content-Length.
type fileBody struct {
	io.ReadCloser
	read int64
}

func (b *fileBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.read += int64(n)
	return n, err
}

func parseModelID(raw string) (string, string, error) {
	if raw == "" {
		return "", "", nil
	}
	provider, model, ok := strings.Cut(raw, "/")
	if !ok || provider == "" || model == "" {
		return "", "", apperror.New(400, "model must be provider-id/model-id", nil)
	}
	return provider, model, nil
}

func readJSON(c *gin.Context, dst any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxJSONBytes)
	decoder := json.NewDecoder(c.Request.Body)
	if err := decoder.Decode(dst); err != nil {
		if _, tooBig := errors.AsType[*http.MaxBytesError](err); tooBig {
			transport.RespondError(c, apperror.New(413, "the request body is larger than 1 MB", err))
		} else {
			transport.RespondError(c, apperror.New(400, "invalid JSON request body", err))
		}
		return false
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if _, tooBig := errors.AsType[*http.MaxBytesError](err); tooBig {
			transport.RespondError(c, apperror.New(413, "the request body is larger than 1 MB", err))
		} else {
			transport.RespondError(c, apperror.New(400, "request body must contain one JSON value", err))
		}
		return false
	}
	return true
}

func parseMultipart(c *gin.Context, maxBody int64) (*multipart.Form, int64, error) {
	body := &fileBody{ReadCloser: c.Request.Body}
	c.Request.Body = http.MaxBytesReader(c.Writer, body, maxBody)
	if err := c.Request.ParseMultipartForm(8 << 20); err != nil {
		if c.Request.MultipartForm != nil {
			_ = c.Request.MultipartForm.RemoveAll()
		}
		if _, tooBig := errors.AsType[*http.MaxBytesError](err); tooBig {
			return nil, body.read, apperror.New(413, "the request body is larger than the allowed limit", err)
		}
		return nil, body.read, apperror.New(400, "invalid multipart request", err)
	}
	return c.Request.MultipartForm, body.read, nil
}

func multipartFiles(form *multipart.Form) map[string][]*multipart.FileHeader {
	if form == nil || form.File == nil {
		return nil
	}
	return form.File
}

func fieldModality(field string) (string, int64) {
	switch field {
	case "image", "reference", "first_frame", "last_frame":
		return "image/", MaxImageBytes
	case "audio", "audio_reference":
		return "audio/", MaxAudioBytes
	case "video":
		return "video/", MaxVideoBytes
	default:
		return "", 0
	}
}

func openMedia(header *multipart.FileHeader, field, role string) (dservice.Media, error) {
	mediaType := header.Header.Get("Content-Type")
	parsedType, _, parseErr := mime.ParseMediaType(mediaType)
	if mediaType == "" || parseErr != nil || strings.EqualFold(parsedType, "application/octet-stream") {
		return dservice.Media{}, apperror.New(400, "send the file's media type", nil)
	}
	prefix, capBytes := fieldModality(role)
	if prefix == "" || !strings.HasPrefix(strings.ToLower(parsedType), prefix) {
		return dservice.Media{}, apperror.New(400, fmt.Sprintf("%s must use %s media type", field, prefix+"*"), nil)
	}
	if header.Size > capBytes {
		return dservice.Media{}, apperror.New(413, fmt.Sprintf("the file is larger than %d MB", capBytes>>20), nil)
	}
	file, err := header.Open()
	if err != nil {
		return dservice.Media{}, apperror.New(400, "could not read the file", err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, capBytes+1))
	if err != nil {
		return dservice.Media{}, apperror.New(400, "could not read the file", err)
	}
	if int64(len(data)) > capBytes {
		return dservice.Media{}, apperror.New(413, fmt.Sprintf("the file is larger than %d MB", capBytes>>20), nil)
	}
	return dservice.Media{MediaType: mediaType, Data: data, Name: header.Filename}, nil
}

func sortedFileFields(files map[string][]*multipart.FileHeader) []string {
	fields := make([]string, 0, len(files))
	for field := range files {
		fields = append(fields, field)
	}
	sort.Strings(fields)
	return fields
}

func maxMediaBody(kind string) (int64, bool) {
	switch kind {
	case "image", "music":
		return 2 * MaxImageBytes, true
	case "video":
		// Frames are images; the largest input video takes is an audio reference.
		return 2 * MaxAudioBytes, true
	case "tts":
		return maxJSONBytes, true
	default:
		return 0, false
	}
}

func (s *server) describe(c *gin.Context) {
	form, bodySize, err := parseMultipart(c, MaxVideoBytes+multipartSlack)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	defer form.RemoveAll()
	kind := c.Request.FormValue("kind")
	if kind != "image" && kind != "video" && kind != "audio" {
		transport.RespondError(c, apperror.New(400, "kind must be image, video, or audio", nil))
		return
	}
	capBytes := int64(MaxImageBytes)
	if kind == "audio" {
		capBytes = MaxAudioBytes
	} else if kind == "video" {
		capBytes = MaxVideoBytes
	}
	if bodySize > capBytes+multipartSlack {
		transport.RespondError(c, apperror.New(413, fmt.Sprintf("the request body is larger than %d MB", (capBytes+multipartSlack)>>20), nil))
		return
	}
	files := multipartFiles(form)
	for _, field := range sortedFileFields(files) {
		if field != "file" {
			transport.RespondError(c, apperror.New(400, fmt.Sprintf("%s does not apply to --%s", field, kind), nil))
			return
		}
	}
	if len(files["file"]) != 1 {
		transport.RespondError(c, apperror.New(400, "send exactly one file in the \"file\" field", nil))
		return
	}
	field := map[string]string{"image": "image", "video": "video", "audio": "audio"}[kind]
	input, err := openMedia(files["file"][0], "file", field)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	if int64(len(input.Data)) > capBytes {
		transport.RespondError(c, apperror.New(413, fmt.Sprintf("the file is larger than %d MB", capBytes>>20), nil))
		return
	}
	providerID, modelID, err := parseModelID(c.Request.FormValue("model"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	out, err := s.svc.Describe(declaredContent(c), providerID, modelID, appmedia.DescribeRequest{Input: input, Prompt: c.Request.FormValue("prompt")})
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"text": out.Text, "model": out.Model})
}

type embeddingsRequest struct {
	Model string   `json:"model"`
	Texts []string `json:"texts"`
}

func (s *server) embeddings(c *gin.Context) {
	var req embeddingsRequest
	if !readJSON(c, &req) {
		return
	}
	if len(req.Texts) < 1 || len(req.Texts) > 256 {
		transport.RespondError(c, apperror.New(400, "texts must contain 1 to 256 items", nil))
		return
	}
	for i, text := range req.Texts {
		if strings.TrimSpace(text) == "" {
			transport.RespondError(c, apperror.New(400, fmt.Sprintf("texts[%d] must not be blank", i), nil))
			return
		}
	}
	providerID, modelID, err := parseModelID(req.Model)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	vectors, model, err := s.svc.EmbedFor(dservice.WithoutProjectContent(c.Request.Context()), providerID, modelID, req.Texts)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"model": model, "vectors": vectors})
}

type rerankRequest struct {
	Model     string   `json:"model"`
	Query     string   `json:"query"`
	Documents []string `json:"documents"`
}

type rerankResult struct {
	Index    int     `json:"index"`
	Score    float64 `json:"score"`
	Document string  `json:"document"`
}

func (s *server) rerank(c *gin.Context) {
	var req rerankRequest
	if !readJSON(c, &req) {
		return
	}
	if strings.TrimSpace(req.Query) == "" {
		transport.RespondError(c, apperror.New(400, "query must not be blank", nil))
		return
	}
	if len(req.Documents) < 1 || len(req.Documents) > 256 {
		transport.RespondError(c, apperror.New(400, "documents must contain 1 to 256 items", nil))
		return
	}
	for i, document := range req.Documents {
		if strings.TrimSpace(document) == "" {
			transport.RespondError(c, apperror.New(400, fmt.Sprintf("documents[%d] must not be blank", i), nil))
			return
		}
	}
	providerID, modelID, err := parseModelID(req.Model)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	ranked, model, err := s.svc.RerankFor(dservice.WithoutProjectContent(c.Request.Context()), providerID, modelID, req.Query, req.Documents)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	results := make([]rerankResult, 0, len(ranked))
	for _, item := range ranked {
		if item.Index < 0 || item.Index >= len(req.Documents) {
			transport.RespondError(c, apperror.New(502, "the model returned an invalid document index", nil))
			return
		}
		results = append(results, rerankResult{Index: item.Index, Score: item.Score, Document: req.Documents[item.Index]})
	}
	c.JSON(http.StatusOK, gin.H{"model": model, "results": results})
}

func (s *server) generations(c *gin.Context) {
	// The largest accepted request is video's: twice the audio cap. The
	// parsed kind applies its own, possibly tighter, body limit below.
	form, bodySize, err := parseMultipart(c, 2*MaxAudioBytes)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	defer form.RemoveAll()
	kind := c.Request.FormValue("kind")
	bodyLimit, ok := maxMediaBody(kind)
	if !ok {
		transport.RespondError(c, apperror.New(400, "kind must be image, video, tts, or music", nil))
		return
	}
	if bodySize > bodyLimit {
		transport.RespondError(c, apperror.New(413, fmt.Sprintf("the request body is larger than %d MB", bodyLimit>>20), nil))
		return
	}
	prompt := c.Request.FormValue("prompt")
	if strings.TrimSpace(prompt) == "" {
		transport.RespondError(c, apperror.New(400, "prompt must not be blank", nil))
		return
	}
	providerID, modelID, err := parseModelID(c.Request.FormValue("model"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	files := multipartFiles(form)
	allowed := map[string]bool{}
	switch kind {
	case "image", "music":
		allowed["reference"] = true
	case "video":
		allowed["first_frame"], allowed["last_frame"], allowed["audio_reference"] = true, true, true
	}
	for _, field := range sortedFileFields(files) {
		if !allowed[field] {
			cliField := strings.ReplaceAll(field, "_", "-")
			transport.RespondError(c, apperror.New(400, fmt.Sprintf("--%s does not apply to --%s", cliField, kind), nil))
			return
		}
	}
	if len(files["first_frame"]) > 1 || len(files["last_frame"]) > 1 || (kind == "music" && len(files["reference"]) > 1) {
		transport.RespondError(c, apperror.New(400, "too many files for this generation field", nil))
		return
	}
	readMany := func(field string) ([]dservice.Media, error) {
		out := make([]dservice.Media, 0, len(files[field]))
		for _, header := range files[field] {
			item, err := openMedia(header, field, field)
			if err != nil {
				return nil, err
			}
			out = append(out, item)
		}
		return out, nil
	}
	switch kind {
	case "image":
		references, err := readMany("reference")
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		out, identity, err := s.svc.GenerateImageFor(declaredContent(c), providerID, modelID, dservice.ImageRequest{Prompt: prompt, References: references, Count: 1})
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		if len(out) == 0 {
			transport.RespondError(c, apperror.New(502, "the model returned no image", nil))
			return
		}
		writeMedia(c, out[0].Data, out[0].MediaType, identity)
	case "video":
		var first, last *dservice.Media
		if len(files["first_frame"]) == 1 {
			items, err := readMany("first_frame")
			if err != nil {
				transport.RespondError(c, err)
				return
			}
			first = &items[0]
		}
		if len(files["last_frame"]) == 1 {
			items, err := readMany("last_frame")
			if err != nil {
				transport.RespondError(c, err)
				return
			}
			last = &items[0]
		}
		audio, err := readMany("audio_reference")
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		out, identity, err := s.svc.GenerateVideoFor(declaredContent(c), providerID, modelID,
			dservice.VideoRequest{Prompt: prompt, FirstFrame: first, LastFrame: last, References: audio}, nil)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		writeMedia(c, out.Data, out.MediaType, identity)
	case "tts":
		out, identity, err := s.svc.SpeakFor(declaredContent(c), providerID, modelID, dservice.SpeechRequest{Text: prompt})
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		writeMedia(c, out.Data, out.MediaType, identity)
	case "music":
		var reference *dservice.Media
		if len(files["reference"]) == 1 {
			items, err := readMany("reference")
			if err != nil {
				transport.RespondError(c, err)
				return
			}
			reference = &items[0]
		}
		req := dservice.MusicRequest{Prompt: prompt}
		if reference != nil {
			req.ReferenceImage, req.ReferenceMediaType = reference.Data, reference.MediaType
		}
		out, identity, err := s.svc.GenerateMusicFor(declaredContent(c), providerID, modelID, req)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		writeMedia(c, out.Audio, out.MediaType, identity)
	}
}

func writeMedia(c *gin.Context, data []byte, mediaType, identity string) {
	if mediaType != "" {
		c.Header("Content-Type", mediaType)
	}
	if identity != "" {
		c.Header("X-NusaShell-Model", identity)
	}
	c.Data(http.StatusOK, mediaType, data)
}
