package job

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// StudioMedia is the explicit-model media surface a studio room uses. The
// role-based media application implements it; jobs never choose roles.
type StudioMedia interface {
	GenerateImageWith(ctx context.Context, providerID, modelID string, opts valueobject.MediaOptions, req dservice.ImageRequest) ([]dservice.Media, error)
	GenerateVideoWith(ctx context.Context, providerID, modelID string, opts valueobject.MediaOptions, req dservice.VideoRequest, progress dservice.VideoProgress) (dservice.Media, error)
	SpeakWith(ctx context.Context, providerID, modelID string, opts valueobject.MediaOptions, req dservice.SpeechRequest) (dservice.Media, error)
	GenerateMusicWith(ctx context.Context, providerID, modelID string, opts valueobject.MediaOptions, req dservice.MusicRequest) (dservice.MusicResult, error)
}

type studioExec struct{}

func (studioExec) refuse(effort *enum.Effort, upstream *string) error {
	return AgentPickRefusal(enum.RuntimeStudio, effort, upstream)
}

func (studioExec) rejectEnvironment(conv *aggregate.Conversation) error {
	if conv.Environment() != enum.EnvironmentLocal {
		return apperror.New(400, "studio rooms run only in the local environment", nil)
	}
	return nil
}

func (studioExec) resolve(ctx context.Context, d Deps, _ string, conv *aggregate.Conversation, driver EnvironmentDriver, providerID, modelID string, opts *SendOptions) (resolvedRoute, error) {
	if d.Media == nil {
		return resolvedRoute{}, apperror.New(501, "studio media generation is not available in this build", nil)
	}
	kind := conv.Studio()
	if kind == "" {
		return resolvedRoute{}, apperror.New(500, "studio executor entered a non-studio room", nil)
	}
	if providerID == "" {
		providerID = conv.ProviderID()
	}
	if modelID == "" {
		modelID = conv.ModelID()
	}
	if providerID == "" || modelID == "" {
		return resolvedRoute{}, apperror.New(409, fmt.Sprintf("the studio room has no %s model bound", kind), nil)
	}
	if d.Providers == nil {
		return resolvedRoute{}, apperror.New(503, "providers unavailable", nil)
	}
	prov, err := d.Providers.Load(ctx, providerID)
	if err != nil {
		return resolvedRoute{}, err
	}
	model, ok := prov.Model(modelID)
	if !ok {
		return resolvedRoute{}, apperror.New(404, fmt.Sprintf("provider %s has no model %s", providerID, modelID), nil)
	}
	if !model.ServesType(kind) {
		return resolvedRoute{}, apperror.New(400, fmt.Sprintf("the studio binding names %s, which is not a %s model", modelID, kind), nil)
	}
	if err := seedStudioOptions(conv, providerID, modelID, model, opts != nil && opts.StudioOptions != nil); err != nil {
		return resolvedRoute{}, err
	}
	// A studio without an explicit workspace roots its generated files in the
	// boss workspace's media folder. Creation goes through the selected
	// workspace port; application code never opens host directories itself.
	if len(conv.Messages()) == 0 && conv.Workspace() == "" && (opts == nil || opts.Workspace == "") {
		if d.StudioRoot == nil {
			return resolvedRoute{}, apperror.New(503, "studio workspace is unavailable", nil)
		}
		base, err := d.StudioRoot()
		if err != nil {
			return resolvedRoute{}, err
		}
		folder := kind.String()
		if kind == enum.ModelTypeSpeech {
			folder = "audio"
		}
		dir := filepath.Join(base, folder)
		if scope, ok := dservice.ContactAccessFrom(ctx); ok && !scope.AllowsFolder(dir) {
			return resolvedRoute{}, apperror.NewCoded(403, "channel_access", "this contact cannot use the studio workspace", nil)
		}
		if driver.Workspace() == nil {
			return resolvedRoute{}, apperror.New(500, "environment workspace unavailable", nil)
		}
		sess, rel, err := driver.Workspace().OpenAnchor(ctx, dir)
		if err != nil {
			return resolvedRoute{}, apperror.New(400, "invalid studio workspace", err)
		}
		if err := sess.MkdirAll(rel, 0o700); err != nil {
			_ = sess.Close()
			return resolvedRoute{}, apperror.New(500, "could not create the studio workspace", err)
		}
		if err := sess.Close(); err != nil {
			return resolvedRoute{}, err
		}
		conv.SetWorkspace(dir)
	}
	// Whatever workspace the room ended on — pre-existing, caller-chosen,
	// or the folder just created — a scoped contact must be allowed into it.
	if scope, ok := dservice.ContactAccessFrom(ctx); ok && !scope.AllowsFolder(TurnWorkspace(conv, driver)) {
		return resolvedRoute{}, apperror.NewCoded(403, "channel_access", "this contact cannot use the studio workspace", nil)
	}
	return resolvedRoute{prov: prov, model: model, providerID: providerID, modelID: modelID}, nil
}

func (studioExec) run(ctx context.Context, d Deps, convID string, conv *aggregate.Conversation, driver EnvironmentDriver, user entity.Message, rt resolvedRoute, onEvent event.TurnEventHandler, _ *SteeringInput, _ valueobject.TurnOrigin, _ string) error {
	kind := conv.Studio()
	dir := TurnWorkspace(conv, driver)
	media, err := generateStudio(ctx, d, conv, dir, driver, user, rt, kind, onEvent)
	if err != nil {
		return err
	}
	reply, err := studioReply(ctx, dir, driver, media, rt.modelID, kind)
	if err != nil {
		return err
	}
	conv.Append(reply)
	if _, err := d.Convs.AppendMessage(ctx, convID, reply); err != nil {
		return err
	}
	if onEvent != nil {
		for _, part := range reply.Parts() {
			if a, ok := part.Media(); ok {
				onEvent(event.NewMediaEvent(a))
			}
		}
		onEvent(event.NewFinishedEvent(enum.FinishReasonStop, valueobject.Usage{}))
	}
	return nil
}

// seedStudioOptions replaces the room's generation options with the new
// model's saved options whenever the binding changes and this send or bind
// carries no options. Endpoint options are model-specific, so moving them to
// another model would send values the new endpoint never meant.
func seedStudioOptions(conv *aggregate.Conversation, providerID, modelID string, model entity.Model, ownerSent bool) error {
	if ownerSent || (conv.ProviderID() == providerID && conv.ModelID() == modelID) {
		return nil
	}
	return conv.SetStudioOptions(model.MediaOptions())
}

func generateStudio(ctx context.Context, d Deps, conv *aggregate.Conversation, dir string, driver EnvironmentDriver, user entity.Message, rt resolvedRoute, kind enum.ModelType, onEvent event.TurnEventHandler) ([]dservice.Media, error) {
	read := func(a valueobject.Attachment) (dservice.Media, error) {
		encoded, mediaType, err := wire.ResolveBase64(a, wire.MediaRoot{Dir: dir, Store: driver.Workspace()})
		if err != nil {
			return dservice.Media{}, err
		}
		raw, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return dservice.Media{}, apperror.New(400, "attachment is not valid base64", err)
		}
		return dservice.Media{MediaType: mediaType, Data: raw}, nil
	}
	opts := conv.StudioOptions()
	switch kind {
	case enum.ModelTypeImage:
		params := conv.StudioParams()
		req := dservice.ImageRequest{
			Prompt: user.Content(), AspectRatio: params.AspectRatio(),
			Size: params.Size(), Count: params.Count(),
		}
		for _, a := range user.Attachments() {
			if a.Modality() != enum.ModalityImage {
				return nil, apperror.New(400, "an image studio takes image references only", nil)
			}
			m, err := read(a)
			if err != nil {
				return nil, err
			}
			req.References = append(req.References, m)
		}
		return d.Media.GenerateImageWith(ctx, rt.providerID, rt.modelID, opts, req)
	case enum.ModelTypeVideo:
		params := conv.StudioParams()
		req := dservice.VideoRequest{
			Prompt: user.Content(), AspectRatio: params.AspectRatio(), Resolution: params.Resolution(),
			Duration: params.Duration(), GenerateAudio: params.GenerateAudio(),
		}
		images := 0
		for _, a := range user.Attachments() {
			m, err := read(a)
			if err != nil {
				return nil, err
			}
			switch a.Modality() {
			case enum.ModalityImage:
				images++
				switch images {
				case 1:
					req.FirstFrame = &m
				case 2:
					req.LastFrame = &m
				default:
					return nil, apperror.New(400, "a video studio takes at most two image attachments: first frame, then last frame", nil)
				}
			case enum.ModalityAudio:
				req.References = append(req.References, m)
			default:
				return nil, apperror.New(400, "a video studio takes image frames and audio references only", nil)
			}
		}
		waitCtx, cancel := context.WithTimeout(ctx, 30*time.Minute)
		defer cancel()
		video, err := d.Media.GenerateVideoWith(waitCtx, rt.providerID, rt.modelID, opts, req, func(status string) {
			if onEvent != nil {
				onEvent(event.NewNoticeEvent(enum.NoticeInfo, "Video", "video: "+status))
			}
		})
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, err
		}
		return []dservice.Media{video}, nil
	case enum.ModelTypeSpeech:
		if len(user.Attachments()) > 0 {
			return nil, apperror.New(400, "a speech studio takes text only; attachments are not accepted", nil)
		}
		audio, err := d.Media.SpeakWith(ctx, rt.providerID, rt.modelID, opts, dservice.SpeechRequest{Text: user.Content()})
		if err != nil {
			return nil, err
		}
		return []dservice.Media{audio}, nil
	case enum.ModelTypeMusic:
		req := dservice.MusicRequest{Prompt: user.Content()}
		for _, a := range user.Attachments() {
			if a.Modality() != enum.ModalityImage {
				return nil, apperror.New(400, "a music studio takes image references only", nil)
			}
			if len(req.ReferenceImage) > 0 {
				return nil, apperror.New(400, "a music studio takes at most one reference image", nil)
			}
			m, err := read(a)
			if err != nil {
				return nil, err
			}
			req.ReferenceImage = m.Data
			req.ReferenceMediaType = m.MediaType
		}
		track, err := d.Media.GenerateMusicWith(ctx, rt.providerID, rt.modelID, opts, req)
		if err != nil {
			return nil, err
		}
		return []dservice.Media{{MediaType: track.MediaType, Data: track.Audio}}, nil
	}
	return nil, apperror.New(500, "unknown studio kind", fmt.Errorf("%s", kind))
}

func studioReply(ctx context.Context, dir string, driver EnvironmentDriver, media []dservice.Media, modelID string, kind enum.ModelType) (entity.Message, error) {
	if driver.Workspace() == nil {
		return entity.Message{}, apperror.New(500, "environment workspace unavailable", nil)
	}
	sess, err := driver.Workspace().Open(ctx, dir)
	if err != nil {
		return entity.Message{}, apperror.New(500, "could not open the studio workspace", err)
	}
	defer sess.Close()
	noun := kind.String()
	if kind == enum.ModelTypeSpeech {
		noun = "audio"
	}
	reply, err := entity.NewMessage(enum.RoleAssistant, fmt.Sprintf("%s generated by %s", noun, modelID))
	if err != nil {
		return entity.Message{}, err
	}
	parts := []entity.MessagePart{{Kind: entity.MessagePartText, Text: reply.Content()}}
	stamp := time.Now().Format("20060102-150405")
	id, _ := valueobject.NewID("m", "")
	short := strings.TrimPrefix(id.String(), "m_")
	if len(short) > 8 {
		short = short[:8]
	}
	for i, item := range media {
		name := stamp + "-" + short
		if len(media) > 1 {
			name += fmt.Sprintf("-%d", i+1)
		}
		name += mediaExt(item.MediaType)
		if err := sess.WriteFile(name, item.Data, 0o600); err != nil {
			return entity.Message{}, apperror.New(500, "the generated media could not be written", err)
		}
		att, err := valueobject.NewAttachment(sess.AttachmentURI(name), item.MediaType)
		if err != nil {
			return entity.Message{}, err
		}
		att.SetName(name)
		sum := sha256.Sum256(item.Data)
		att.SetSHA256(hex.EncodeToString(sum[:]))
		parts = append(parts, entity.NewMediaPart(att))
	}
	reply.SetParts(parts)
	return reply, nil
}

func mediaExt(mediaType string) string {
	_, sub, ok := strings.Cut(mediaType, "/")
	if !ok || sub == "" {
		return ".bin"
	}
	sub = strings.ToLower(strings.Split(sub, ";")[0])
	switch sub {
	case "jpeg":
		return ".jpg"
	case "mpeg":
		return ".mp3"
	case "x-wav", "wave":
		return ".wav"
	case "svg+xml":
		return ".svg"
	}
	var b strings.Builder
	for _, r := range sub {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return ".bin"
	}
	return "." + b.String()
}

func (studioExec) commit(conv *aggregate.Conversation, rt resolvedRoute, _ SendOptions) {
	conv.SetProviderID(rt.providerID)
	conv.SetModelID(rt.modelID)
}

func (studioExec) rememberFresh(conv *aggregate.Conversation, rt resolvedRoute, _ SendOptions) {
	conv.SetProviderID(rt.providerID)
	conv.SetModelID(rt.modelID)
}
func (studioExec) retire(Deps, string, string, string, *aggregate.Conversation) {}
func (studioExec) retireUnconditionally() bool                                  { return false }
func (studioExec) followUpRelay() bool                                          { return false }

func (studioExec) snapshot(conv *aggregate.Conversation, askedProvider, askedModel string) ActiveBinding {
	if askedProvider == "" {
		askedProvider = conv.ProviderID()
	}
	if askedModel == "" {
		askedModel = conv.ModelID()
	}
	return ActiveBinding{Kind: enum.RuntimeStudio, ProviderID: askedProvider, ModelID: askedModel}
}

func (e studioExec) edit(ctx context.Context, d Deps, j *Edit, conv *aggregate.Conversation, driver EnvironmentDriver, sealed bool, _, _ string, onEvent event.TurnEventHandler) error {
	convID := j.ConvID()
	if err := d.Convs.RewriteFrom(ctx, convID, j.MsgID, j.Input); err != nil {
		return err
	}
	if sealed {
		var err error
		if conv, err = d.Convs.Load(ctx, convID); err != nil {
			return err
		}
	}
	if j.Opts.StudioOptions != nil {
		if err := conv.SetStudioOptions(*j.Opts.StudioOptions); err != nil {
			return err
		}
	}
	if j.Opts.StudioParams != nil {
		if err := conv.SetStudioParams(*j.Opts.StudioParams); err != nil {
			return err
		}
	}
	rt, err := e.resolve(ctx, d, convID, conv, driver, j.ProviderID, j.ModelID, &j.Opts)
	if err != nil {
		return err
	}
	last := conv.Last()
	if last == nil {
		return apperror.New(409, "a studio edit needs a prompt to regenerate", nil)
	}
	studioService := enum.ServiceUnknown
	if rt.prov != nil {
		studioService = rt.prov.ServiceKind()
	}
	j.fact.dispatched(rt.providerID, rt.modelID, rt.fallback != nil, studioService)
	if err := e.run(ctx, d, convID, conv, driver, *last, rt, onEvent, j.mailbox(), j.Opts.Origin, j.ModelID); err != nil {
		return err
	}
	e.commit(conv, rt, j.Opts)
	return d.Convs.Save(ctx, conv)
}

func (studioExec) resume(context.Context, Deps, *Resume, *aggregate.Conversation, EnvironmentDriver, event.TurnEventHandler) error {
	return apperror.New(409, "a studio room has nothing to resume; send the prompt again", nil)
}

func (studioExec) replace(context.Context, Deps, string, *aggregate.Conversation, EnvironmentDriver, entity.Message, *SendOptions, event.TurnEventHandler, valueobject.TurnOrigin, string) error {
	return apperror.New(409, "a studio room has nothing to resume; send the prompt again", nil)
}
