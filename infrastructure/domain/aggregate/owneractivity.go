package aggregate

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	// ownerActivityDays is the chat-day window the activity block covers.
	ownerActivityDays = 14
	// ownerActivityMinDays is how many chat days must carry a chat before
	// the block says anything — fewer reads as noise, not a habit.
	ownerActivityMinDays = 5
	// ownerActivityDayStart is the local hour a chat day begins: a 04:00
	// message belongs to the day that just started, a 03:59 one to the
	// day before.
	ownerActivityDayStart = 4
)

// dayNote is one chat day's earliest chat: when it happened and which
// stored line it was.
type dayNote struct {
	at time.Time
	id string
}

// OwnerActivity is the owner's own-chat footprint over the last
// ownerActivityDays chat days — the first chat of each day, nothing
// more. A chat day starts at ownerActivityDayStart local, so the block
// reads "usual hours" the way the owner lives them, not the way UTC
// slices them.
type OwnerActivity struct {
	loc   *time.Location
	now   time.Time
	start time.Time
	days  map[time.Time]dayNote // chat-day civil date → earliest chat
}

// NewOwnerActivity opens the window ending at now's chat day. loc nil
// reads as UTC.
func NewOwnerActivity(now time.Time, loc *time.Location) *OwnerActivity {
	if loc == nil {
		loc = time.UTC
	}
	first := chatDayDate(now, loc).AddDate(0, 0, -(ownerActivityDays - 1))
	return &OwnerActivity{
		loc:   loc,
		now:   now,
		start: time.Date(first.Year(), first.Month(), first.Day(), ownerActivityDayStart, 0, 0, 0, loc),
		days:  map[time.Time]dayNote{},
	}
}

// chatDayDate is the civil date of t's chat day: the date of t shifted
// back by the day-start hour, in loc.
func chatDayDate(t time.Time, loc *time.Location) time.Time {
	l := t.In(loc).Add(-ownerActivityDayStart * time.Hour)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, loc)
}

// Start is the window's first instant: 04:00 local of the first chat
// day, built with time.Date so a DST boundary lands right.
func (a *OwnerActivity) Start() time.Time { return a.start }

// Note records a chat line: the earliest message of its chat day wins.
// Anything before Start or not before now is ignored.
func (a *OwnerActivity) Note(at time.Time, messageID string) {
	if at.Before(a.start) || !at.Before(a.now) {
		return
	}
	day := chatDayDate(at, a.loc)
	if cur, ok := a.days[day]; ok && !at.Before(cur.at) {
		return
	}
	a.days[day] = dayNote{at: at, id: messageID}
}

// Block renders the activity block for the learn prompt, or "" while
// fewer than ownerActivityMinDays chat days carry a chat.
func (a *OwnerActivity) Block() string {
	if len(a.days) < ownerActivityMinDays {
		return ""
	}
	days := make([]time.Time, 0, len(a.days))
	for d := range a.days {
		days = append(days, d)
	}
	sort.Slice(days, func(i, j int) bool { return days[i].Before(days[j]) })
	var b strings.Builder
	b.WriteString("<owner_activity>\n")
	fmt.Fprintf(&b, "First chat of the day, last %d days, %s (a day starts at %02d:00):\n",
		ownerActivityDays, a.loc.String(), ownerActivityDayStart)
	for _, d := range days {
		n := a.days[d]
		b.WriteString(n.at.In(a.loc).Format("Mon 2006-01-02 15:04") + "\n")
	}
	b.WriteString("</owner_activity>")
	return b.String()
}

// Quoted answers the message a piece of evidence quotes from the
// activity block: whitespace-folded evidence that contains a line's full
// date-and-time and is itself contained in that line. Always false while
// the block itself is empty.
func (a *OwnerActivity) Quoted(evidence string) (messageID string, ok bool) {
	if len(a.days) < ownerActivityMinDays {
		return "", false
	}
	folded := strings.Join(strings.Fields(evidence), " ")
	if folded == "" {
		return "", false
	}
	for _, n := range a.days {
		local := n.at.In(a.loc)
		stamp := local.Format("2006-01-02 15:04")
		line := local.Format("Mon ") + stamp
		if strings.Contains(folded, stamp) && strings.Contains(line, folded) {
			return n.id, true
		}
	}
	return "", false
}
