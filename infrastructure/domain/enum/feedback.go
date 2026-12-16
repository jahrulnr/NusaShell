package enum

// FeedbackVerdict is the owner's rating of an assistant reply.
type FeedbackVerdict string

const (
	FeedbackLike    FeedbackVerdict = "like"
	FeedbackDislike FeedbackVerdict = "dislike"
)

func (v FeedbackVerdict) String() string { return string(v) }

func ParseFeedbackVerdict(v string) (FeedbackVerdict, bool) {
	switch v := FeedbackVerdict(v); v {
	case FeedbackLike, FeedbackDislike:
		return v, true
	}
	return "", false
}
