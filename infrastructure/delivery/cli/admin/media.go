package admin

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const describeHelp = `Usage: nusashell describe (--image PATH | --audio PATH | --video PATH) [--prompt TEXT] [--model PROVIDER/MODEL]

Read one file with a model through the running server and print the answer.

  --image PATH    an image; the vision model (models.vision) answers --prompt
  --video PATH    a video; needs a vision model that declares video input
  --audio PATH    an audio file; prints the transcript from the speech-to-text
                  model (models.transcription). --prompt does not apply.
  --prompt TEXT   the question about an image or video (required for those)
  --model P/M     use this provider model for this call only; the role is not
                  changed. P/M is provider-id/model-id, split at the first /.

Files leave this machine only when media.reading_consent is on (Settings → Models).

Examples:
  nusashell describe --image ./photo.png --prompt "What is shown?"
  nusashell describe --video ./clip.mp4 --prompt "Describe the scene changes"
  nusashell describe --audio ./voice.m4a
  nusashell describe --image ./chart.png --prompt "Read the values" --model openrouter/google/gemini-2.5-flash
`

const embeddingHelp = `Usage: nusashell embedding [--model PROVIDER/MODEL] [TEXT...]

Embed each TEXT through the running server and print JSON, one vector per
text in input order:
  {"model":"provider/model","vectors":[[...],...]}
With no TEXT, reads one text per line from stdin; a blank line is an error.

  --model P/M     use this provider model for this call only; the default is
                  the embedding role (models.embedding)

Examples:
  nusashell embedding "first text" "second text"
  printf 'alpha\nbeta\n' | nusashell embedding
  nusashell embedding --model openai/text-embedding-3-small "hello"
`

const rerankHelp = `Usage: nusashell rerank --query TEXT --document TEXT [--document TEXT...] [--model PROVIDER/MODEL]

Score each document against the query through the running server and print
JSON, highest score first (equal scores keep input order):
  {"model":"provider/model","results":[{"index":0,"score":0.91,"document":"..."},...]}

  --query TEXT      the query (required)
  --document TEXT   one document; repeat for more (1 to 256)
  --model P/M       use this provider model for this call only; the default is
                    the rerank role (models.rerank). The memory.rerank switch
                    does not apply here.

Example:
  nusashell rerank --query "reset password" --document "Account recovery steps" --document "Pricing table"
`

const createHelp = `Usage: nusashell create (--image | --video | --tts | --music) --prompt TEXT [options]

Generate one media file through the running server and print its saved path.

  --image           an image (models.image)
  --video           a video (models.video); this can take minutes
  --tts             speech of --prompt (models.speech)
  --music           a music track (models.music)
  --prompt TEXT     what to make; for --tts, the words to speak (required)
  --model P/M       use this provider model for this call only; the role is
                    not changed
  --output-dir DIR  an existing directory for the file (default: current directory)

References:
  --reference PATH        --image: an image to edit or draw from (repeatable)
                          --music: one image the track should follow
  --first-frame PATH      --video: the opening frame image
  --last-frame PATH       --video: the closing frame image
  --audio-reference PATH  --video: an audio track to follow (repeatable)

Files are named nusashell-<kind>-<YYYYMMDD-HHMMSS>-<8 hex>.<ext> and never
overwrite an existing file.

Examples:
  nusashell create --image --prompt "a lighthouse at dusk, watercolor"
  nusashell create --image --prompt "make it night" --reference ./day.png
  nusashell create --video --prompt "waves rolling in" --first-frame ./beach.png
  nusashell create --tts --prompt "Words to speak" --output-dir ./out
  nusashell create --music --prompt "lo-fi beat for studying"
`

// Media clock and random source are package variables so filename tests can
// pin both values while production uses local time and crypto randomness.
var mediaNow = time.Now
var mediaRandom io.Reader = rand.Reader

type mediaFile struct {
	path      string
	field     string
	file      *os.File
	name      string
	mediaType string
}

func (f *mediaFile) close() { _ = f.file.Close() }

type mediaStrings []string

func (m *mediaStrings) String() string { return strings.Join(*m, ",") }
func (m *mediaStrings) Set(value string) error {
	*m = append(*m, value)
	return nil
}

type mediaFlags struct {
	addr, model string
	positionals []string
	provided    map[string]bool
	help        bool
}

func parseMediaFlags(cmd string, args []string, stderr io.Writer, add func(*flag.FlagSet)) (mediaFlags, bool) {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	addr := fs.String("addr", "", "server host:port")
	model := fs.String("model", "", "provider-id/model-id")
	help := fs.Bool("help", false, "show help")
	helpShort := fs.Bool("h", false, "show help")
	add(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", cmd, err)
		return mediaFlags{}, false
	}
	provided := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { provided[f.Name] = true })
	if *help || *helpShort {
		return mediaFlags{addr: *addr, model: *model, positionals: pos, provided: provided, help: true}, true
	}
	if _, _, err := splitMediaModel(*model); err != nil {
		mediaUsageError(stderr, cmd, "--model must be provider-id/model-id")
		return mediaFlags{}, false
	}
	return mediaFlags{addr: *addr, model: *model, positionals: pos, provided: provided}, true
}

func splitMediaModel(raw string) (string, string, error) {
	if raw == "" {
		return "", "", nil
	}
	provider, model, ok := strings.Cut(raw, "/")
	if !ok || provider == "" || model == "" {
		return "", "", errors.New("invalid model")
	}
	return provider, model, nil
}

func printMediaHelp(out io.Writer, text string) {
	fmt.Fprint(out, strings.ReplaceAll(text, "nusashell", CLIName))
}

func mediaUsageError(stderr io.Writer, cmd, text string) int {
	fmt.Fprintf(stderr, "%s: %s\n", cmd, text)
	return 2
}

func unexpectedMediaArg(stderr io.Writer, cmd string, pos []string) int {
	if len(pos) > 0 {
		return mediaUsageError(stderr, cmd, "unexpected argument "+pos[0])
	}
	return 0
}

func mediaContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt)
}

func inspectMediaFile(cmd, path, modality string) (*mediaFile, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %s: %v", cmd, path, err)
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, fmt.Errorf("%s: %s: %v", cmd, path, err)
	}
	if !info.Mode().IsRegular() {
		file.Close()
		return nil, fmt.Errorf("%s: %s: not a regular file", cmd, path)
	}
	prefix := make([]byte, 512)
	n, readErr := io.ReadFull(file, prefix)
	if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
		file.Close()
		return nil, fmt.Errorf("%s: %s: %v", cmd, path, readErr)
	}
	mediaType := mime.TypeByExtension(filepath.Ext(path))
	if mediaType == "" {
		mediaType = http.DetectContentType(prefix[:n])
	}
	if parsed, _, parseErr := mime.ParseMediaType(mediaType); parseErr == nil {
		mediaType = parsed
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		file.Close()
		return nil, fmt.Errorf("%s: %s: %v", cmd, path, err)
	}
	if !strings.HasPrefix(strings.ToLower(mediaType), modality+"/") {
		file.Close()
		noun := map[string]string{"image": "an image", "audio": "an audio file", "video": "a video"}[modality]
		return nil, fmt.Errorf("%s: %s is %s, not %s", cmd, path, mediaType, noun)
	}
	return &mediaFile{path: path, file: file, name: filepath.Base(path), mediaType: mediaType}, nil
}

func streamMultipart(ctx context.Context, s *serverClient, path string, fields map[string]string, files []*mediaFile) (*http.Response, error) {
	pipeReader, pipeWriter := io.Pipe()
	writer := multipart.NewWriter(pipeWriter)
	writeDone := make(chan error, 1)
	go func() {
		var err error
		keys := make([]string, 0, len(fields))
		for key := range fields {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if err = writer.WriteField(key, fields[key]); err != nil {
				break
			}
		}
		if err == nil {
			for _, input := range files {
				header := make(textproto.MIMEHeader)
				header.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": input.field, "filename": input.name}))
				header.Set("Content-Type", input.mediaType)
				var part io.Writer
				part, err = writer.CreatePart(header)
				if err == nil {
					_, err = io.Copy(part, input.file)
				}
				if err != nil {
					break
				}
			}
		}
		if err == nil {
			err = writer.Close()
		}
		if err != nil {
			_ = pipeWriter.CloseWithError(err)
		} else {
			_ = pipeWriter.Close()
		}
		writeDone <- err
	}()
	req, err := s.requestStream(ctx, http.MethodPost, path, nil, pipeReader, -1, writer.FormDataContentType())
	if err != nil {
		_ = pipeReader.CloseWithError(err)
		<-writeDone
		return nil, err
	}
	resp, err := s.http.Do(req)
	if err != nil {
		_ = pipeReader.CloseWithError(err)
		<-writeDone
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		_ = pipeReader.Close()
		<-writeDone
		return resp, nil
	}
	if err := <-writeDone; err != nil {
		resp.Body.Close()
		return nil, err
	}
	return resp, nil
}

func printServerError(stderr io.Writer, err error) int {
	printErr(stderr, err)
	return 1
}

func serverError(resp *http.Response, method, path string) error {
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	return responseError(method, path, resp.Status, raw)
}

func serverJSON(ctx context.Context, s *serverClient, path string, body any, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return s.call(ctx, http.MethodPost, path, nil, raw, out)
}

func writeJSONResult(stdout, stderr io.Writer, response map[string]json.RawMessage) error {
	if err := json.NewEncoder(stdout).Encode(response); err != nil {
		return err
	}
	var model string
	if raw := response["model"]; len(raw) > 0 && json.Unmarshal(raw, &model) == nil && model != "" {
		fmt.Fprintf(stderr, "model: %s\n", model)
	}
	return nil
}

// Describe reads one image, audio file, or video through the running server.
func Describe(args []string, stdout, stderr io.Writer) int {
	var image, audio, video, prompt string
	flags, ok := parseMediaFlags("describe", args, stderr, func(fs *flag.FlagSet) {
		fs.StringVar(&image, "image", "", "image path")
		fs.StringVar(&audio, "audio", "", "audio path")
		fs.StringVar(&video, "video", "", "video path")
		fs.StringVar(&prompt, "prompt", "", "question for image/video")
	})
	if !ok {
		return 2
	}
	if flags.help {
		printMediaHelp(stdout, describeHelp)
		return 0
	}
	if code := unexpectedMediaArg(stderr, "describe", flags.positionals); code != 0 {
		return code
	}
	selected, modality := "", ""
	count := 0
	for _, pair := range []struct{ path, kind string }{{image, "image"}, {audio, "audio"}, {video, "video"}} {
		if pair.path != "" {
			selected, modality = pair.path, pair.kind
			count++
		}
	}
	if count != 1 {
		return mediaUsageError(stderr, "describe", "give exactly one of --image, --audio, --video")
	}
	if (modality == "image" || modality == "video") && strings.TrimSpace(prompt) == "" {
		return mediaUsageError(stderr, "describe", "--prompt is required for --image and --video")
	}
	if modality == "audio" && flags.provided["prompt"] {
		return mediaUsageError(stderr, "describe", "--audio prints the transcript; --prompt does not apply")
	}
	input, err := inspectMediaFile("describe", selected, modality)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	defer input.close()
	ctx, cancel := mediaContext()
	defer cancel()
	s, err := dialServer(ctx, flags.addr)
	if err != nil {
		return printServerError(stderr, err)
	}
	defer s.close()
	fields := map[string]string{"kind": modality, "prompt": prompt}
	if flags.model != "" {
		fields["model"] = flags.model
	}
	input.field = "file"
	resp, err := streamMultipart(ctx, s, "/api/media/describe", fields, []*mediaFile{input})
	if err != nil {
		return printServerError(stderr, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return printServerError(stderr, serverError(resp, http.MethodPost, "/api/media/describe"))
	}
	var result struct {
		Text  string `json:"text"`
		Model string `json:"model"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&result); err != nil {
		resp.Body.Close()
		return printServerError(stderr, err)
	}
	resp.Body.Close()
	fmt.Fprintln(stdout, result.Text)
	if result.Model != "" {
		fmt.Fprintf(stderr, "model: %s\n", result.Model)
	}
	return 0
}

// Embedding embeds positional texts or one text per input line through the server.
func Embedding(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	flags, ok := parseMediaFlags("embedding", args, stderr, func(*flag.FlagSet) {})
	if !ok {
		return 2
	}
	if flags.help {
		printMediaHelp(stdout, embeddingHelp)
		return 0
	}
	texts := append([]string(nil), flags.positionals...)
	if len(texts) == 0 {
		reader := bufio.NewReader(stdin)
		for lineNumber := 1; ; lineNumber++ {
			line, err := reader.ReadString('\n')
			if len(line) > 0 {
				if strings.HasSuffix(line, "\n") {
					line = strings.TrimSuffix(line, "\n")
					line = strings.TrimSuffix(line, "\r")
				}
				if strings.TrimSpace(line) == "" {
					return mediaUsageError(stderr, "embedding", fmt.Sprintf("text %d is blank", lineNumber))
				}
				texts = append(texts, line)
				if len(texts) > 256 {
					return mediaUsageError(stderr, "embedding", "at most 256 texts per call")
				}
			}
			if err != nil {
				if err != io.EOF {
					return printServerError(stderr, err)
				}
				break
			}
		}
		if len(texts) == 0 {
			return mediaUsageError(stderr, "embedding", "no text given — pass TEXT arguments or one text per stdin line")
		}
	} else {
		for i, text := range texts {
			if strings.TrimSpace(text) == "" {
				return mediaUsageError(stderr, "embedding", fmt.Sprintf("text %d is blank", i+1))
			}
		}
		if len(texts) > 256 {
			return mediaUsageError(stderr, "embedding", "at most 256 texts per call")
		}
	}
	ctx, cancel := mediaContext()
	defer cancel()
	s, err := dialServer(ctx, flags.addr)
	if err != nil {
		return printServerError(stderr, err)
	}
	defer s.close()
	body := map[string]any{"texts": texts}
	if flags.model != "" {
		body["model"] = flags.model
	}
	var response map[string]json.RawMessage
	if err := serverJSON(ctx, s, "/api/media/embeddings", body, &response); err != nil {
		return printServerError(stderr, err)
	}
	if err := writeJSONResult(stdout, stderr, response); err != nil {
		return printServerError(stderr, err)
	}
	return 0
}

// Rerank ranks the provided documents against a query through the running server.
func Rerank(args []string, stdout, stderr io.Writer) int {
	var query string
	var documents mediaStrings
	flags, ok := parseMediaFlags("rerank", args, stderr, func(fs *flag.FlagSet) {
		fs.StringVar(&query, "query", "", "query text")
		fs.Var(&documents, "document", "document text (repeatable)")
	})
	if !ok {
		return 2
	}
	if flags.help {
		printMediaHelp(stdout, rerankHelp)
		return 0
	}
	if code := unexpectedMediaArg(stderr, "rerank", flags.positionals); code != 0 {
		return code
	}
	if strings.TrimSpace(query) == "" {
		return mediaUsageError(stderr, "rerank", "--query is required")
	}
	if len(documents) == 0 {
		return mediaUsageError(stderr, "rerank", "give at least one --document")
	}
	for i, document := range documents {
		if strings.TrimSpace(document) == "" {
			return mediaUsageError(stderr, "rerank", fmt.Sprintf("document %d is blank", i+1))
		}
	}
	if len(documents) > 256 {
		return mediaUsageError(stderr, "rerank", "at most 256 documents per call")
	}
	ctx, cancel := mediaContext()
	defer cancel()
	s, err := dialServer(ctx, flags.addr)
	if err != nil {
		return printServerError(stderr, err)
	}
	defer s.close()
	body := map[string]any{"query": query, "documents": documents}
	if flags.model != "" {
		body["model"] = flags.model
	}
	var response map[string]json.RawMessage
	if err := serverJSON(ctx, s, "/api/media/rerank", body, &response); err != nil {
		return printServerError(stderr, err)
	}
	if err := writeJSONResult(stdout, stderr, response); err != nil {
		return printServerError(stderr, err)
	}
	return 0
}

// Create generates one media artifact and saves it without replacing an existing file.
func Create(args []string, stdout, stderr io.Writer) int {
	var image, video, tts, music bool
	var prompt, outputDir string
	var references, audioReferences mediaStrings
	var firstFrames, lastFrames mediaStrings
	flags, ok := parseMediaFlags("create", args, stderr, func(fs *flag.FlagSet) {
		fs.BoolVar(&image, "image", false, "image generation")
		fs.BoolVar(&video, "video", false, "video generation")
		fs.BoolVar(&tts, "tts", false, "speech generation")
		fs.BoolVar(&music, "music", false, "music generation")
		fs.StringVar(&prompt, "prompt", "", "generation prompt")
		fs.StringVar(&outputDir, "output-dir", "", "existing output directory")
		fs.Var(&references, "reference", "reference file (repeatable)")
		fs.Var(&firstFrames, "first-frame", "first video frame (once)")
		fs.Var(&lastFrames, "last-frame", "last video frame (once)")
		fs.Var(&audioReferences, "audio-reference", "video audio reference (repeatable)")
	})
	if !ok {
		return 2
	}
	if flags.help {
		printMediaHelp(stdout, createHelp)
		return 0
	}
	if code := unexpectedMediaArg(stderr, "create", flags.positionals); code != 0 {
		return code
	}
	kind, count := "", 0
	for _, candidate := range []struct {
		enabled bool
		name    string
	}{{image, "image"}, {video, "video"}, {tts, "tts"}, {music, "music"}} {
		if candidate.enabled {
			kind, count = candidate.name, count+1
		}
	}
	if count != 1 {
		return mediaUsageError(stderr, "create", "give exactly one of --image, --video, --tts, --music")
	}
	if strings.TrimSpace(prompt) == "" {
		return mediaUsageError(stderr, "create", "--prompt is required")
	}
	if _, _, err := splitMediaModel(flags.model); err != nil {
		return mediaUsageError(stderr, "create", "--model must be provider-id/model-id")
	}
	if len(firstFrames) > 1 {
		return mediaUsageError(stderr, "create", "--first-frame can be given once")
	}
	if len(lastFrames) > 1 {
		return mediaUsageError(stderr, "create", "--last-frame can be given once")
	}
	firstFrame, lastFrame := "", ""
	if len(firstFrames) > 0 {
		firstFrame = firstFrames[0]
	}
	if len(lastFrames) > 0 {
		lastFrame = lastFrames[0]
	}
	if firstFrame != "" && kind != "video" {
		return mediaUsageError(stderr, "create", "--first-frame does not apply to --"+kind)
	}
	if lastFrame != "" && kind != "video" {
		return mediaUsageError(stderr, "create", "--last-frame does not apply to --"+kind)
	}
	if len(audioReferences) > 0 && kind != "video" {
		return mediaUsageError(stderr, "create", "--audio-reference does not apply to --"+kind)
	}
	if len(references) > 0 && kind != "image" && kind != "music" {
		return mediaUsageError(stderr, "create", "--reference does not apply to --"+kind)
	}
	if kind == "music" && len(references) > 1 {
		return mediaUsageError(stderr, "create", "--music takes at most one --reference")
	}
	if outputDir == "" {
		var err error
		outputDir, err = os.Getwd()
		if err != nil {
			return mediaUsageError(stderr, "create", err.Error())
		}
	}
	info, err := os.Stat(outputDir)
	if err != nil || !info.IsDir() {
		return mediaUsageError(stderr, "create", "--output-dir "+outputDir+" is not an existing directory")
	}
	inputs := make([]*mediaFile, 0, len(references)+len(audioReferences)+2)
	addFile := func(path, field, modality string) error {
		input, err := inspectMediaFile("create", path, modality)
		if err != nil {
			return err
		}
		input.field = field
		inputs = append(inputs, input)
		return nil
	}
	for _, path := range references {
		if err := addFile(path, "reference", "image"); err != nil {
			for _, in := range inputs {
				in.close()
			}
			fmt.Fprintln(stderr, err)
			return 2
		}
	}
	if firstFrame != "" {
		if err := addFile(firstFrame, "first_frame", "image"); err != nil {
			for _, in := range inputs {
				in.close()
			}
			fmt.Fprintln(stderr, err)
			return 2
		}
	}
	if lastFrame != "" {
		if err := addFile(lastFrame, "last_frame", "image"); err != nil {
			for _, in := range inputs {
				in.close()
			}
			fmt.Fprintln(stderr, err)
			return 2
		}
	}
	for _, path := range audioReferences {
		if err := addFile(path, "audio_reference", "audio"); err != nil {
			for _, in := range inputs {
				in.close()
			}
			fmt.Fprintln(stderr, err)
			return 2
		}
	}
	defer func() {
		for _, in := range inputs {
			in.close()
		}
	}()
	ctx, cancel := mediaContext()
	defer cancel()
	s, err := dialServer(ctx, flags.addr)
	if err != nil {
		return printServerError(stderr, err)
	}
	defer s.close()
	if kind == "video" {
		fmt.Fprintln(stderr, "waiting for the video — this can take minutes")
	}
	fields := map[string]string{"kind": kind, "prompt": prompt}
	if flags.model != "" {
		fields["model"] = flags.model
	}
	resp, err := streamMultipart(ctx, s, "/api/media/generations", fields, inputs)
	if err != nil {
		return printServerError(stderr, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return printServerError(stderr, serverError(resp, http.MethodPost, "/api/media/generations"))
	}
	identity := resp.Header.Get("X-NusaShell-Model")
	if err := saveGenerated(resp, kind, outputDir, identity, stdout, stderr); err != nil {
		return printServerError(stderr, err)
	}
	return 0
}

func saveGenerated(resp *http.Response, kind, outputDir, identity string, stdout, stderr io.Writer) error {
	defer resp.Body.Close()
	mediaType := resp.Header.Get("Content-Type")
	if parsed, _, err := mime.ParseMediaType(mediaType); err == nil {
		mediaType = parsed
	}
	ext := map[string]string{
		"image/png": "png", "image/jpeg": "jpg", "image/webp": "webp", "image/gif": "gif",
		"video/mp4": "mp4", "video/webm": "webm", "video/quicktime": "mov",
		"audio/mpeg": "mp3", "audio/wav": "wav", "audio/x-wav": "wav", "audio/wave": "wav",
		"audio/ogg": "ogg", "audio/opus": "opus", "audio/flac": "flac", "audio/aac": "aac", "audio/mp4": "m4a",
	}[mediaType]
	if ext == "" {
		ext = "bin"
	}
	var output *os.File
	var path string
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		var random [4]byte
		if _, err := io.ReadFull(mediaRandom, random[:]); err != nil {
			return err
		}
		name := fmt.Sprintf("nusashell-%s-%s-%s.%s", kind, mediaNow().Local().Format("20060102-150405"), hex.EncodeToString(random[:]), ext)
		path = filepath.Join(outputDir, name)
		output, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	if output == nil {
		return fmt.Errorf("could not choose a unique output filename after 5 tries")
	}
	_, copyErr := io.Copy(output, resp.Body)
	closeErr := output.Close()
	if copyErr != nil {
		_ = os.Remove(path)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(path)
		return closeErr
	}
	if identity != "" {
		fmt.Fprintf(stderr, "model: %s\n", identity)
	}
	_, err = fmt.Fprintln(stdout, path)
	return err
}
