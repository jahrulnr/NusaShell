package conversation

import (
	"slices"

	"github.com/gin-gonic/gin"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"

	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
)

// Pagination bounds from the contract: list pages default to 30 (50 for
// history windows), capped at 100.
const (
	defaultListLimit    = 30
	defaultWindowStart  = -50
	defaultWindowLength = 50
	maxLimit            = 100
)

type conversationPage struct {
	Data []conversationDTO  `json:"data"`
	Page transport.PageMeta `json:"page"`
}

type messagePage struct {
	EffectiveStart int          `json:"effectiveStart"`
	NextStart      *int         `json:"nextStart"`
	Total          int          `json:"total"`
	HasMore        bool         `json:"hasMore"`
	Messages       []messageDTO `json:"messages"`
}

func (s *server) list(c *gin.Context) {
	// workerOf answers the complete set of one room's worker rooms — the
	// parent's Workers tab — so it pages like channelLinked: offset, limit,
	// projectId, and channelLinked do not combine with it. An empty value
	// is absent.
	workersOf := c.Query("workerOf")
	if workersOf != "" {
		if c.Query("offset") != "" || c.Query("limit") != "" {
			transport.WriteProblem(c, 400, "invalid_argument", "workerOf answers every worker of the room; offset and limit do not apply")
			return
		}
		if c.Query("projectId") != "" || c.Query("channelLinked") != "" || c.Query("automationRooms") != "" {
			transport.WriteProblem(c, 400, "invalid_argument", "workerOf cannot be combined with projectId, channelLinked, or automationRooms")
			return
		}
	}
	// channelLinked=true answers the complete set of chat-linked rooms in one
	// response — the sidebar's Channels section must never depend on a page —
	// so offset and limit do not apply to it.
	automation := c.Query("automationRooms")
	switch automation {
	case "":
	case "true":
		if c.Query("projectId") != "" || c.Query("channelLinked") != "" || workersOf != "" {
			transport.WriteProblem(c, 400, "invalid_argument", "automationRooms cannot be combined with projectId, channelLinked, or workerOf")
			return
		}
	default:
		transport.WriteProblem(c, 400, "invalid_argument", "automationRooms must be true")
		return
	}
	linked := c.Query("channelLinked")
	switch linked {
	case "":
	case "true":
		if c.Query("offset") != "" || c.Query("limit") != "" {
			transport.WriteProblem(c, 400, "invalid_argument", "channelLinked answers every linked room; offset and limit do not apply")
			return
		}
	default:
		transport.WriteProblem(c, 400, "invalid_argument", "channelLinked must be true")
		return
	}
	// skillBuilds=true answers the skill builder rooms — machinery the
	// ordinary list leaves out — through the ordinary paged path: q,
	// offset, and limit apply as usual. An empty value is absent.
	builds := c.Query("skillBuilds")
	switch builds {
	case "":
	case "true":
		if c.Query("projectId") != "" || c.Query("channelLinked") != "" || c.Query("automationRooms") != "" || workersOf != "" {
			transport.WriteProblem(c, 400, "invalid_argument", "skillBuilds cannot be combined with projectId, channelLinked, automationRooms, or workerOf")
			return
		}
	default:
		transport.WriteProblem(c, 400, "invalid_argument", "skillBuilds must be true")
		return
	}
	offset, limit, ok := transport.ParsePageParams(c, defaultListLimit, maxLimit)
	if !ok {
		return
	}
	q := c.Query("q")
	var infos []drepo.ConversationInfo
	var err error
	if workersOf != "" {
		infos, err = s.reads.Workers(c.Request.Context(), workersOf)
	} else if builds == "true" {
		infos, err = s.reads.SkillBuilds(c.Request.Context())
	} else {
		infos, err = s.reads.List(c.Request.Context())
	}
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	if automation == "true" {
		infos = slices.DeleteFunc(infos, func(i drepo.ConversationInfo) bool { return !i.AutomationRoom() })
	}
	// q narrows the list to titles carrying every word of the query and
	// ranks exact, then prefix, then the rest; the filters below keep that
	// order, and an empty q leaves the list as it was.
	if words := appconversation.ThreadWords(q); len(words) > 0 {
		infos = appconversation.RankThreads(infos, q, words)
	}
	// projectId narrows the list to one project's threads, so a project
	// shows all of its threads whatever the main list has paged in.
	if pid := c.Query("projectId"); pid != "" {
		infos = slices.DeleteFunc(infos, func(i drepo.ConversationInfo) bool { return i.ProjectID != pid })
	}
	total := len(infos)
	var page []drepo.ConversationInfo
	switch {
	case workersOf != "":
		// Workers already answers the complete set.
		page = infos
		total = len(page)
		offset, limit = 0, total
	case linked == "true":
		page = slices.DeleteFunc(infos, func(i drepo.ConversationInfo) bool { return len(i.ChatLinks) == 0 })
		total = len(page)
		offset, limit = 0, total
	default:
		page = transport.SlicePage(infos, offset, limit)
	}
	out := conversationPage{
		Data: make([]conversationDTO, 0, len(page)),
		Page: transport.PageMeta{Offset: offset, Limit: limit, Total: total,
			HasMore: offset+len(page) < total},
	}
	for _, i := range page {
		dto := toConversation(i)
		// The live transport turn and the wait behind it ride list items
		// too — a freshly loaded sidebar marks active rooms and their
		// queues without per-room detail reads. Nil lookups leave the
		// fields off the wire.
		if s.live != nil {
			if turnID, kind, ok := s.live.ActiveTurn(i.ID); ok {
				dto.ActiveTurnID = turnID
				dto.ActiveTurnKind = kind
			}
		}
		if s.queue != nil {
			dto.Waiting = s.queue.QueueDepth(i.ID)
		}
		if s.turns != nil {
			dto.TurnActive = s.turns.TurnActive(i.ID)
			dto.Compacting = s.turns.Compacting(i.ID)
		}
		dto.Inputs = s.inputQueueState(c.Request.Context(), i.ID)
		s.applyLifecycle(c.Request.Context(), i, &dto)
		// One room's unreadable pick must not blind the owner to every other room:
		// the row keeps its place and says so, and opening the room shows why.
		dto.Pending, dto.PendingUnreadable = pendingView(c.Request.Context(), s.reads, i.ID)
		out.Data = append(out.Data, dto)
	}
	c.JSON(200, out)
}
