package aggregate

import "testing"

// mustChildConv builds a fresh room for a test that marks it as another
// room's child or machinery.
func mustChildConv(t *testing.T, id string) *Conversation {
	t.Helper()
	c, err := NewConversation(id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}
