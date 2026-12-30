package whisper

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// TranscribeOffline runs one local inference: the audio bytes are
// normalized to 16 kHz mono 16-bit PCM (WAV decoded in-process; other
// formats through ffmpeg on PATH), written to a temp dir, and handed to
// whisper-cli.
func (e *Engine) TranscribeOffline(ctx context.Context, req dservice.OfflineTranscriptionRequest) (string, error) {
	if len(req.Audio.Data) == 0 {
		return "", fmt.Errorf("whisper: audio data is empty")
	}

	modelPath, err := resolveModel(e.modelDir, req.Model)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(modelPath); err != nil {
		return "", fmt.Errorf("whisper: model not valid: %w", err)
	}

	bin, err := e.lookupBinary()
	if err != nil {
		return "", err
	}

	wav, err := normalizeTo16kMonoWav(ctx, req.Audio.Data)
	if err != nil {
		return "", err
	}

	work, err := os.MkdirTemp("", "nusashell-stt-*")
	if err != nil {
		return "", fmt.Errorf("whisper: temp dir: %w", err)
	}
	defer os.RemoveAll(work)

	in := filepath.Join(work, "in.wav")
	if err := os.WriteFile(in, wav, 0o644); err != nil {
		return "", fmt.Errorf("whisper: write input: %w", err)
	}
	out := filepath.Join(work, "out") // whisper-cli adds ".txt"

	args := []string{"-m", modelPath, "-f", in, "-nt", "-otxt", "-of", out}
	lang := strings.TrimSpace(req.Language)
	if lang == "" {
		lang = "auto"
	}
	// whisper-cli defaults to -l en when omitted, not auto-detection.
	args = append(args, "-l", lang)
	if e.prompt != "" {
		args = append(args, "--prompt", e.prompt)
	}

	timeout := e.timeout
	if timeout <= 0 {
		timeout = inferTimeout
	}
	timeoutCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(timeoutCtx, bin, args...)
	cmd.Env = system.LoginEnviron(os.Environ())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	start := time.Now()
	err = cmd.Run()
	elapsed := time.Since(start)

	if timeoutCtx.Err() == context.DeadlineExceeded {
		return "", fmt.Errorf("whisper: timed out after %s of inference", elapsed.Round(time.Millisecond))
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		msg := lastLine(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("whisper-cli failed (%s): %s", elapsed.Round(time.Millisecond), msg)
	}

	raw, err := os.ReadFile(out + ".txt")
	if err != nil {
		return "", fmt.Errorf("whisper: read transcript: %w", err)
	}
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return "", fmt.Errorf("whisper: empty transcript after %s of inference", elapsed.Round(time.Millisecond))
	}
	return text, nil
}

// normalizeTo16kMonoWav guarantees whisper-cli's required input format
// (16-bit PCM, mono, 16 kHz). WAV input is decoded in-process and
// re-encoded (whisper-cli rejects f32/other-rate WAVs entirely); other
// formats go through piped ffmpeg producing int16 PCM, then get the WAV
// header.
func normalizeTo16kMonoWav(ctx context.Context, data []byte) ([]byte, error) {
	if samples, err := decodeWavInProcess(data); err == nil {
		return encodeWav16(floatToInt16(samples)), nil
	}
	i16s, err := decodeViaFFmpegInt16(ctx, data)
	if err != nil {
		return nil, err
	}
	return encodeWav16(i16s), nil
}

// floatToInt16 scales float samples [-1, 1] into int16 with clipping.
func floatToInt16(in []float32) []int16 {
	out := make([]int16, len(in))
	for i, s := range in {
		if s > 1 {
			s = 1
		}
		if s < -1 {
			s = -1
		}
		out[i] = int16(s * 32767)
	}
	return out
}

// lastLine returns the last non-empty line of s (whisper-cli errors land
// at the end of stderr after the model-load banner).
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for _, line := range slices.Backward(lines) {
		if line := strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}
