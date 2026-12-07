package valueobject

const (
	// BoardActorKindOwner is the human owner acting on a board.
	BoardActorKindOwner = "owner"
	// BoardActorKindThread is a conversation acting on a board.
	BoardActorKindThread = "thread"
)

// BoardActor is who acted on a board: the owner, or a thread (by id, with its
// @label/title snapshot at the time for display).
type BoardActor struct {
	Kind string // "owner" | "thread"
	ID   string // conversation id for a thread; "" for owner
	Name string // display snapshot: "@label" or thread title; "owner" for owner
}

func OwnerActor() BoardActor {
	return BoardActor{Kind: BoardActorKindOwner, Name: "owner"}
}

func ThreadActor(convID, label, title string) BoardActor {
	name := title
	if label != "" {
		name = "@" + label
	}
	return BoardActor{Kind: BoardActorKindThread, ID: convID, Name: name}
}

func (a BoardActor) IsOwner() bool { return a.Kind == BoardActorKindOwner }

func (a BoardActor) IsZero() bool { return a == BoardActor{} }
