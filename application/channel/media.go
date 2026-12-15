package appchannel

import (
	"context"
	"path/filepath"
	"strings"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// MediaFile downloads one archived message's media on the named channel.
func (a *App) MediaFile(ctx context.Context, channel, chat, id string) (dservice.ChannelFile, error) {
	a.mu.Lock()
	ch, known := a.channels[channel]
	a.mu.Unlock()
	if !known {
		return dservice.ChannelFile{}, apperror.NewNotFoundError("channel "+channel, nil)
	}
	src, ok := ch.(dservice.MediaSource)
	if !ok {
		return dservice.ChannelFile{}, apperror.New(404, "this channel has no media download", nil)
	}
	return src.MediaFile(ctx, chat, id)
}

// SaveMedia stores a downloaded file and returns its absolute path.
func (a *App) SaveMedia(ctx context.Context, file dservice.ChannelFile) (string, error) {
	_, att, err := a.uploads.Save(ctx, file.Name, file.MediaType, file.Data)
	if err != nil {
		return "", err
	}
	path, ok := strings.CutPrefix(att.URI(), "file://")
	if !ok {
		return "", apperror.New(500, "the upload store answered a non-file reference", nil)
	}
	return filepath.Clean(path), nil
}
