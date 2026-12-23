// Package contact is the WebUI boundary for contacts: the people who may
// talk to the assistant on a chat channel, the groups it may answer in, what
// a stranger gets, and the senders recently turned away (ADR-0015).
package contact

import (
	"context"
	"strconv"

	"github.com/gin-gonic/gin"

	appcontact "github.com/jahrulnr/nusashell/application/contact"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Service is the contact use case. *appcontact.App satisfies it.
type Service interface {
	List(ctx context.Context, q appcontact.ListQuery) (appcontact.ListPage, error)
	Get(ctx context.Context, id string) (appcontact.View, error)
	Create(ctx context.Context, in appcontact.CreateInput) (appcontact.View, error)
	Update(ctx context.Context, id string, in appcontact.UpdateInput) (appcontact.View, error)
	Delete(ctx context.Context, id string) error
	Merge(ctx context.Context, intoID, fromID string) (appcontact.View, error)
	Suggestions(ctx context.Context) ([]appcontact.Suggestion, error)
	Groups(ctx context.Context) ([]appcontact.GroupView, error)
	SaveGroup(ctx context.Context, in appcontact.GroupView) (appcontact.GroupView, error)
	DeleteGroup(ctx context.Context, channel, chatID string) error
	UnknownRule(ctx context.Context, channel string) (string, error)
	SetUnknownRule(ctx context.Context, channel, rule string) error
	Intake(ctx context.Context, channel string) (enum.ChannelIntake, error)
	SetIntake(ctx context.Context, channel, intake string) error
	Replies(ctx context.Context, channel string) (enum.ChannelReplies, error)
	SetReplies(ctx context.Context, channel, replies string) error
	Requests(ctx context.Context) ([]valueobject.ContactRequest, error)
	DismissRequests(ctx context.Context, channel, externalID string) error
	Policies(ctx context.Context) ([]appcontact.PolicyView, error)
	SavePolicy(ctx context.Context, id string, rules valueobject.AccessRules) (appcontact.PolicyView, error)
	// DirectoryPage is one filtered, searched page of one kind of the
	// unified directory; DirectoryEntry is one entry's own page with its
	// duplicate candidates resolved (ADR-0015 §1).
	DirectoryPage(ctx context.Context, q appcontact.DirectoryQuery) (appcontact.DirectoryPage, error)
	DirectoryEntry(ctx context.Context, key string) (appcontact.DirectoryEntryView, error)
}

// Register mounts the routes under /api. A nil service registers nothing.
func Register(api *gin.RouterGroup, svc Service) {
	if svc == nil {
		return
	}
	api.GET("/contacts", func(c *gin.Context) {
		offset, limit, ok := transport.ParsePageParams(c, 50, 200)
		if !ok {
			return
		}
		page, err := svc.List(c.Request.Context(), appcontact.ListQuery{Q: c.Query("q"), Offset: offset, Limit: limit})
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		items := page.Items
		if items == nil {
			items = []appcontact.View{}
		}
		c.JSON(200, gin.H{"items": items, "page": transport.PageMeta{
			Offset: offset, Limit: limit, Total: page.Total,
			HasMore: offset+len(items) < page.Total,
		}})
	})
	api.POST("/contacts", func(c *gin.Context) {
		var in appcontact.CreateInput
		if !transport.DecodeJSON(c, &in) {
			return
		}
		v, err := svc.Create(c.Request.Context(), in)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(201, v)
	})
	api.GET("/contacts/:id", func(c *gin.Context) {
		v, err := svc.Get(c.Request.Context(), c.Param("id"))
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, v)
	})
	api.PATCH("/contacts/:id", func(c *gin.Context) {
		var in appcontact.UpdateInput
		if !transport.DecodeJSON(c, &in) {
			return
		}
		v, err := svc.Update(c.Request.Context(), c.Param("id"), in)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, v)
	})
	api.DELETE("/contacts/:id", func(c *gin.Context) {
		if err := svc.Delete(c.Request.Context(), c.Param("id")); err != nil {
			transport.RespondError(c, err)
			return
		}
		c.Status(204)
	})
	// Merge moves the other contact's identities into this one and removes
	// the other; this one keeps its name, notes, and policy.
	api.POST("/contacts/:id/merge", func(c *gin.Context) {
		var in struct {
			From string `json:"from"`
		}
		if !transport.DecodeJSON(c, &in) {
			return
		}
		v, err := svc.Merge(c.Request.Context(), c.Param("id"), in.From)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, v)
	})
	// The directory answers one kind, filtered, searched, and paged by a
	// keyset cursor — the projection is rebuilt per request, so a page is
	// honest about the moment it was read. A channel's own trouble rides its
	// coverage row, never this status: a WhatsApp that is not paired still
	// answers Telegram's rows.
	api.GET("/contacts/directory", func(c *gin.Context) {
		kind := c.Query("kind")
		if kind == "" {
			kind = "person"
		}
		q := appcontact.DirectoryQuery{
			Kind:   kind,
			Query:  c.Query("q"),
			Filter: c.Query("filter"),
			Cursor: c.Query("cursor"),
		}
		if raw := c.Query("limit"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil {
				transport.RespondError(c, apperror.New(400, "limit must be an integer", nil))
				return
			}
			q.Limit = n
		}
		v, err := svc.DirectoryPage(c.Request.Context(), q)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, v)
	})
	api.GET("/contacts/directory/entry", func(c *gin.Context) {
		key := c.Query("key")
		if key == "" {
			transport.RespondError(c, apperror.New(400, "key is required", nil))
			return
		}
		v, err := svc.DirectoryEntry(c.Request.Context(), key)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, v)
	})
	api.GET("/contact-suggestions", func(c *gin.Context) {
		v, err := svc.Suggestions(c.Request.Context())
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, gin.H{"items": v})
	})
	api.GET("/contact-groups", func(c *gin.Context) {
		v, err := svc.Groups(c.Request.Context())
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, gin.H{"items": v})
	})
	// PUT creates or updates the group named by channel and chatId.
	api.PUT("/contact-groups", func(c *gin.Context) {
		var in appcontact.GroupView
		if !transport.DecodeJSON(c, &in) {
			return
		}
		v, err := svc.SaveGroup(c.Request.Context(), in)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, v)
	})
	api.DELETE("/contact-groups", func(c *gin.Context) {
		if err := svc.DeleteGroup(c.Request.Context(), c.Query("channel"), c.Query("chatId")); err != nil {
			transport.RespondError(c, err)
			return
		}
		c.Status(204)
	})
	api.GET("/access-policies", func(c *gin.Context) {
		v, err := svc.Policies(c.Request.Context())
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, gin.H{"items": v})
	})
	// PUT creates or replaces the owner-defined policy named by id;
	// built-in ids are read-only.
	api.PUT("/access-policies/:id", func(c *gin.Context) {
		var rules valueobject.AccessRules
		if !transport.DecodeJSON(c, &rules) {
			return
		}
		v, err := svc.SavePolicy(c.Request.Context(), c.Param("id"), rules)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, v)
	})
	// A channel's rules: who a stranger's direct chat gets, what a
	// message does when it arrives mid-turn (ADR-0015 §7), and what a
	// chat gets back from a turn (ADR-0015 §9).
	rulesJSON := func(channel string, unknown string, intake string, replies string) gin.H {
		return gin.H{"channel": channel, "unknownSender": unknown, "intake": intake, "replies": replies}
	}
	api.GET("/contact-rules/:channel", func(c *gin.Context) {
		channel := c.Param("channel")
		rule, err := svc.UnknownRule(c.Request.Context(), channel)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		intake, err := svc.Intake(c.Request.Context(), channel)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		replies, err := svc.Replies(c.Request.Context(), channel)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, rulesJSON(channel, rule, intake.String(), replies.String()))
	})
	api.PUT("/contact-rules/:channel", func(c *gin.Context) {
		var in struct {
			UnknownSender *string `json:"unknownSender"`
			Intake        *string `json:"intake"`
			Replies       *string `json:"replies"`
		}
		if !transport.DecodeJSON(c, &in) {
			return
		}
		if in.UnknownSender == nil && in.Intake == nil && in.Replies == nil {
			transport.RespondError(c, apperror.New(400, "nothing to change: send unknownSender, intake, or replies", nil))
			return
		}
		// Each present field is applied on its own; a value the application
		// refuses stops the request there, so the checksummed field is
		// written first and a bad one changes nothing.
		channel := c.Param("channel")
		if in.Intake != nil {
			if err := svc.SetIntake(c.Request.Context(), channel, *in.Intake); err != nil {
				transport.RespondError(c, err)
				return
			}
		}
		if in.Replies != nil {
			if err := svc.SetReplies(c.Request.Context(), channel, *in.Replies); err != nil {
				transport.RespondError(c, err)
				return
			}
		}
		if in.UnknownSender != nil {
			if err := svc.SetUnknownRule(c.Request.Context(), channel, *in.UnknownSender); err != nil {
				transport.RespondError(c, err)
				return
			}
		}
		rule, err := svc.UnknownRule(c.Request.Context(), channel)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		intake, err := svc.Intake(c.Request.Context(), channel)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		replies, err := svc.Replies(c.Request.Context(), channel)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, rulesJSON(channel, rule, intake.String(), replies.String()))
	})
	api.GET("/contact-requests", func(c *gin.Context) {
		v, err := svc.Requests(c.Request.Context())
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, gin.H{"items": v})
	})
	api.DELETE("/contact-requests", func(c *gin.Context) {
		if err := svc.DismissRequests(c.Request.Context(), c.Query("channel"), c.Query("externalId")); err != nil {
			transport.RespondError(c, err)
			return
		}
		c.Status(204)
	})
}
