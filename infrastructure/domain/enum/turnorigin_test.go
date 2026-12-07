package enum

import "testing"

func TestParseTurnOriginKindBoard(t *testing.T) {
	got, ok := ParseTurnOriginKind("board")
	if !ok || got != TurnOriginBoard {
		t.Fatalf("ParseTurnOriginKind(board) = %v, %v", got, ok)
	}
}
