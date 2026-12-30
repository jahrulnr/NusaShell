package enum

// CriticRoom says what a fusion's critic keeps between two reviews: a new
// room starts each one empty, a reused room still holds the earlier ones.
type CriticRoom string

const (
	CriticRoomNew   CriticRoom = "new"
	CriticRoomReuse CriticRoom = "reuse"
)

func (c CriticRoom) String() string { return string(c) }

// ParseCriticRoom reads a stored or submitted mode; anything else is not one.
func ParseCriticRoom(v string) (CriticRoom, bool) {
	switch c := CriticRoom(v); c {
	case CriticRoomNew, CriticRoomReuse:
		return c, true
	}
	return "", false
}
