// Package channel is the HTTP boundary for chat channels: statuses, each
// channel's own settings document, connect/disconnect/logout, the pairing
// QR, the chats linked to a room, and — for the CLI — WhatsApp's joined
// groups, one group's detail, explicit sends, user, contact, and profile
// picture lookups, and the search over the kept messages.
package channel

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	appchannel "github.com/jahrulnr/nusashell/application/channel"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Service is the channel use case. *appchannel.App satisfies it.
type Service interface {
	Statuses() []dservice.ChannelStatus
	Channel(name string) (dservice.Channel, bool)
	Links(ctx context.Context, convID string) ([]appchannel.LinkView, error)
	ChatsPage(ctx context.Context, q appchannel.ChatsQuery) (appchannel.ChatPage, error)
	Unlink(ctx context.Context, convID, key string) error
	Search(ctx context.Context, f drepo.ChatSearch) (drepo.ChatSearchPage, error)
	MediaFile(ctx context.Context, channel, chat, id string) (dservice.ChannelFile, error)
	Logout(ctx context.Context, name string) error
	UpdateSettings(ctx context.Context, name string, raw []byte) error
}

// Register mounts the routes under /api. A nil service registers nothing.
func Register(api *gin.RouterGroup, svc Service) {
	if svc == nil {
		return
	}
	s := &server{svc: svc}
	api.GET("/channels", s.list)
	api.GET("/channels/:name/settings", s.settings)
	api.PUT("/channels/:name/settings", s.updateSettings)
	api.POST("/channels/:name/connect", s.action(func(ctx context.Context, ch dservice.Channel) error { return ch.Connect(ctx) }))
	api.POST("/channels/:name/disconnect", s.action(func(_ context.Context, ch dservice.Channel) error { return ch.Disconnect() }))
	api.POST("/channels/:name/logout", s.logout)
	api.POST("/channels/:name/pair-phone", s.pairPhone)
	api.DELETE("/channels/:name/pair-phone", s.cancelPhonePair)
	api.GET("/channels/:name/qr", s.qr)
	api.GET("/channels/:name/groups", s.groups)
	api.GET("/channels/:name/group", s.group)
	api.POST("/channels/:name/send", s.send)
	api.GET("/channels/:name/user", s.user)
	api.GET("/channels/:name/contacts", s.contacts)
	api.GET("/channels/:name/media", s.media)
	api.GET("/channels/:name/picture", s.picture)
	api.GET("/channels/:name/messages", s.messages)
	api.GET("/chats", s.chats)
	api.GET("/conversations/:id/links", s.links)
	api.DELETE("/conversations/:id/links", s.unlink)
}

type server struct{ svc Service }

func (s *server) channel(c *gin.Context) (dservice.Channel, bool) {
	ch, ok := s.svc.Channel(c.Param("name"))
	if !ok {
		transport.WriteProblem(c, 404, "not_found", "no such channel")
	}
	return ch, ok
}

func (s *server) list(c *gin.Context) {
	c.JSON(200, gin.H{"data": s.svc.Statuses()})
}

func (s *server) settings(c *gin.Context) {
	ch, ok := s.channel(c)
	if !ok {
		return
	}
	raw, err := ch.Settings(c.Request.Context())
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Data(200, "application/json", raw)
}

func (s *server) updateSettings(c *gin.Context) {
	ch, ok := s.channel(c)
	if !ok {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	if err != nil || !json.Valid(raw) {
		transport.WriteProblem(c, 400, "invalid_argument", "body must be a JSON object")
		return
	}
	if err := s.svc.UpdateSettings(c.Request.Context(), ch.Name(), raw); err != nil {
		transport.RespondError(c, err)
		return
	}
	out, err := ch.Settings(c.Request.Context())
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Data(200, "application/json", out)
}

// logout unlinks a channel through the use case, so the forgetting that
// follows an unlink (ADR-0015 §1) runs with it.
func (s *server) logout(c *gin.Context) {
	ch, ok := s.channel(c)
	if !ok {
		return
	}
	if err := s.svc.Logout(c.Request.Context(), ch.Name()); err != nil {
		transport.RespondError(c, apperror.New(400, err.Error(), err))
		return
	}
	c.JSON(200, ch.Status())
}

func (s *server) action(do func(context.Context, dservice.Channel) error) gin.HandlerFunc {
	return func(c *gin.Context) {
		ch, ok := s.channel(c)
		if !ok {
			return
		}
		if err := do(c.Request.Context(), ch); err != nil {
			transport.RespondError(c, apperror.New(400, err.Error(), err))
			return
		}
		c.JSON(200, ch.Status())
	}
}

// pairPhone starts a phone-number pairing attempt on a channel that
// offers one; both answers are the channel status, pairing projection
// included.
func (s *server) pairPhone(c *gin.Context) {
	ch, ok := s.channel(c)
	if !ok {
		return
	}
	pp, ok := ch.(dservice.PhonePairer)
	if !ok {
		transport.WriteProblem(c, 404, "not_found", "this channel cannot pair by phone number")
		return
	}
	var req struct {
		Phone string `json:"phone"`
	}
	if !transport.DecodeJSON(c, &req) {
		return
	}
	if strings.TrimSpace(req.Phone) == "" {
		transport.WriteProblem(c, 400, "invalid_argument", "phone is required")
		return
	}
	if err := pp.PairPhone(c.Request.Context(), req.Phone); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, ch.Status())
}

// cancelPhonePair abandons the channel's active phone-number pairing
// attempt.
func (s *server) cancelPhonePair(c *gin.Context) {
	ch, ok := s.channel(c)
	if !ok {
		return
	}
	pp, ok := ch.(dservice.PhonePairer)
	if !ok {
		transport.WriteProblem(c, 404, "not_found", "this channel cannot pair by phone number")
		return
	}
	if err := pp.CancelPhonePairing(c.Request.Context()); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, ch.Status())
}

func (s *server) qr(c *gin.Context) {
	ch, ok := s.channel(c)
	if !ok {
		return
	}
	png, err := ch.QR(c.Request.Context())
	if err != nil {
		transport.WriteProblem(c, 404, "not_found", err.Error())
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Data(200, "image/png", png)
}

func (s *server) groups(c *gin.Context) {
	ch, ok := s.channel(c)
	if !ok {
		return
	}
	if gl, ok := ch.(groupSource); ok {
		out, err := gl.GroupsJSON(c.Request.Context())
		if err != nil {
			transport.RespondError(c, apperror.New(400, err.Error(), err))
			return
		}
		c.Data(200, "application/json", out)
		return
	}
	transport.WriteProblem(c, 404, "not_found", "this channel has no groups to list")
}

// groupSource is implemented by channels that list joined groups.
type groupSource interface {
	GroupsJSON(ctx context.Context) (json.RawMessage, error)
}

// groupDetailSource is implemented by channels that look up one group.
type groupDetailSource interface {
	GroupJSON(ctx context.Context, id string) (json.RawMessage, error)
}

// The optional capabilities a channel adapter may offer the CLI. Each
// takes and answers the adapter's own JSON shapes.
type (
	explicitSender interface {
		SendJSON(ctx context.Context, req json.RawMessage) (json.RawMessage, error)
	}
	userSource interface {
		UserJSON(ctx context.Context, id string) (json.RawMessage, error)
	}
	contactSource interface {
		ContactsJSON(ctx context.Context, query string, page, limit int) (json.RawMessage, error)
	}
)

// maxSendBody fits one base64 channel file plus the request around it.
const maxSendBody = dservice.MaxChannelFile/3*4 + 1<<20

// send delivers one message the owner sends on purpose, apart from any
// room. A failure past validation is the channel's (502).
func (s *server) send(c *gin.Context) {
	ch, ok := s.channel(c)
	if !ok {
		return
	}
	sender, ok := ch.(explicitSender)
	if !ok {
		transport.WriteProblem(c, 404, "not_found", "this channel cannot send on request")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, maxSendBody+1))
	if err != nil || len(raw) > maxSendBody || !json.Valid(raw) {
		transport.WriteProblem(c, 400, "invalid_argument", "body must be a JSON object within the file limit")
		return
	}
	out, err := sender.SendJSON(c.Request.Context(), raw)
	if err != nil {
		if apperror.As(err).StatusCode() < 500 {
			transport.RespondError(c, err)
		} else {
			transport.WriteProblem(c, 502, "send_failed", err.Error())
		}
		return
	}
	c.Data(200, "application/json", out)
}

func (s *server) user(c *gin.Context) {
	ch, ok := s.channel(c)
	if !ok {
		return
	}
	src, ok := ch.(userSource)
	if !ok {
		transport.WriteProblem(c, 404, "not_found", "this channel has no user lookup")
		return
	}
	out, err := src.UserJSON(c.Request.Context(), c.Query("id"))
	if err != nil {
		transport.RespondError(c, apperror.New(400, err.Error(), err))
		return
	}
	c.Data(200, "application/json", out)
}

func (s *server) contacts(c *gin.Context) {
	ch, ok := s.channel(c)
	if !ok {
		return
	}
	src, ok := ch.(contactSource)
	if !ok {
		transport.WriteProblem(c, 404, "not_found", "this channel has no contacts")
		return
	}
	page, err1 := strconv.Atoi(c.DefaultQuery("page", "1"))
	limit, err2 := strconv.Atoi(c.DefaultQuery("limit", "50"))
	if err1 != nil || err2 != nil {
		transport.WriteProblem(c, 400, "invalid_argument", "page and limit must be numbers")
		return
	}
	out, err := src.ContactsJSON(c.Request.Context(), c.Query("q"), page, limit)
	if err != nil {
		transport.RespondError(c, apperror.New(400, err.Error(), err))
		return
	}
	c.Data(200, "application/json", out)
}

// chatMediaDTO is one media payload a kept message carries, its own or a
// quoted one.
type chatMediaDTO struct {
	MediaID   string `json:"mediaId"`
	Kind      string `json:"kind"`
	MediaType string `json:"mediaType,omitempty"`
	Quoted    bool   `json:"quoted,omitempty"`
}

// chatMessageDTO is one kept message; raw is the channel's own payload,
// present when asked for.
type chatMessageDTO struct {
	Chat       string          `json:"chat"`
	ChatName   string          `json:"chatName,omitempty"`
	ID         string          `json:"id"`
	Sender     string          `json:"sender"`
	SenderName string          `json:"senderName,omitempty"`
	At         time.Time       `json:"at"`
	FromMe     bool            `json:"fromMe"`
	Group      bool            `json:"group"`
	Text       string          `json:"text"`
	Receipt    string          `json:"receipt,omitempty"`
	Explicit   bool            `json:"explicit,omitempty"`
	Raw        json.RawMessage `json:"raw,omitempty"`
	Media      []chatMediaDTO  `json:"media,omitempty"`
}

// media answers one archived message's downloaded media as bytes. The CLI
// may run on another host, so the server keeps no copy; integrity rides in
// the response header.
func (s *server) media(c *gin.Context) {
	chat, id := c.Query("chat"), c.Query("id")
	if chat == "" || id == "" {
		transport.WriteProblem(c, 400, "invalid_argument", "chat and id are required")
		return
	}
	file, err := s.svc.MediaFile(c.Request.Context(), c.Param("name"), chat, id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	sum := sha256.Sum256(file.Data)
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": file.Name}))
	c.Header("X-Content-Sha256", fmt.Sprintf("%x", sum))
	c.Data(200, file.MediaType, file.Data)
}

// group answers one group's detail — name, topic, participants, owner —
// as the channel reports it live.
func (s *server) group(c *gin.Context) {
	ch, ok := s.channel(c)
	if !ok {
		return
	}
	src, ok := ch.(groupDetailSource)
	if !ok {
		transport.WriteProblem(c, 404, "not_found", "this channel has no group lookup")
		return
	}
	id := c.Query("id")
	if id == "" {
		transport.WriteProblem(c, 400, "invalid_argument", "id is required")
		return
	}
	out, err := src.GroupJSON(c.Request.Context(), id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Data(200, "application/json", out)
}

// picture answers a chat's profile picture as bytes, like media: the
// server keeps no copy, and integrity rides in the response header. A
// picture hidden by privacy settings is a deliberate 403 — RespondError
// would fold it into an upstream 502, so it is written directly.
func (s *server) picture(c *gin.Context) {
	ch, ok := s.channel(c)
	if !ok {
		return
	}
	src, ok := ch.(dservice.PictureSource)
	if !ok {
		transport.WriteProblem(c, 404, "not_found", "this channel has no picture download")
		return
	}
	chat := c.Query("chat")
	if chat == "" {
		transport.WriteProblem(c, 400, "invalid_argument", "chat is required")
		return
	}
	full := c.Query("full") == "1" || c.Query("full") == "true"
	file, err := src.PictureFile(c.Request.Context(), chat, full)
	if err != nil {
		if ae := apperror.As(err); ae.StatusCode() == 403 {
			transport.WriteProblem(c, 403, "forbidden", ae.Error())
			return
		}
		transport.RespondError(c, err)
		return
	}
	sum := sha256.Sum256(file.Data)
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": file.Name}))
	c.Header("X-Content-Sha256", fmt.Sprintf("%x", sum))
	c.Data(200, file.MediaType, file.Data)
}

// messages searches one channel's kept messages, newest first.
func (s *server) messages(c *gin.Context) {
	limit, err := strconv.Atoi(c.DefaultQuery("limit", "50"))
	if err != nil {
		transport.WriteProblem(c, 400, "invalid_argument", "limit must be a number")
		return
	}
	kind, err := valueobject.ParseChatMediaKind(c.Query("kind"))
	if err != nil {
		transport.WriteProblem(c, 400, "invalid_argument", err.Error())
		return
	}
	page, err := s.svc.Search(c.Request.Context(), drepo.ChatSearch{
		Channel: c.Param("name"), Query: c.Query("q"), Chat: c.Query("chat"), Sender: c.Query("sender"),
		Cursor: c.Query("cursor"), Limit: limit, Kind: kind, Raw: c.Query("raw") == "1" || c.Query("raw") == "true",
	})
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	out := make([]chatMessageDTO, 0, len(page.Messages))
	for _, m := range page.Messages {
		var media []chatMediaDTO
		for _, mm := range m.Media {
			media = append(media, chatMediaDTO{MediaID: mm.ID, Kind: string(mm.Kind), MediaType: mm.MediaType, Quoted: mm.Quoted})
		}
		out = append(out, chatMessageDTO{Chat: m.Chat, ChatName: m.ChatName, ID: m.ID, Sender: m.Sender, SenderName: m.SenderName,
			At: m.At, FromMe: m.FromMe, Group: m.Group, Text: m.Text, Receipt: string(m.Receipt), Explicit: m.Explicit, Raw: m.Raw, Media: media})
	}
	c.JSON(200, gin.H{"data": out, "nextCursor": page.NextCursor})
}

// chatPage is the /api/chats envelope: one page of linked chats, or the
// single chat ?key= names. Data never marshals null.
type chatPage struct {
	Data []appchannel.LinkView `json:"data"`
	Page transport.PageMeta    `json:"page"`
}

// chats lists the chats a room may send a result to: one page of the
// searchable read, or the single chat ?key= names.
func (s *server) chats(c *gin.Context) {
	key := c.Query("key")
	if key != "" && (c.Query("q") != "" || c.Query("offset") != "" || c.Query("limit") != "") {
		transport.WriteProblem(c, 400, "invalid_argument", "key answers one chat; q, offset and limit do not apply")
		return
	}
	query := appchannel.ChatsQuery{Key: key}
	page := transport.PageMeta{Offset: 0, Limit: 1}
	if key == "" {
		offset, limit, ok := transport.ParsePageParams(c, 30, 100)
		if !ok {
			return
		}
		query.Q, query.Offset, query.Limit = c.Query("q"), offset, limit
		page.Offset, page.Limit = offset, limit
	}
	out, err := s.svc.ChatsPage(c.Request.Context(), query)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	items := out.Items
	if items == nil {
		items = []appchannel.LinkView{}
	}
	page.Total = out.Total
	page.HasMore = page.Offset+len(items) < page.Total
	c.JSON(200, chatPage{Data: items, Page: page})
}

func (s *server) links(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	out, err := s.svc.Links(c.Request.Context(), id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, gin.H{"data": out})
}

func (s *server) unlink(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	key, err := url.QueryUnescape(c.Query("chat"))
	if err != nil || key == "" {
		transport.WriteProblem(c, 400, "invalid_argument", "chat (the link key) is required")
		return
	}
	if err := s.svc.Unlink(c.Request.Context(), id, key); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(204)
}
