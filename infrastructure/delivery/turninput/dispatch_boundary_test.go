package turninput

import "testing"

// A browser send cannot name a sender record. The strict decoder refuses
// dispatch, relay, event, and handoff because SendPayload has no such fields.
func TestDecodeSendRefusesSenderRecords(t *testing.T) {
	for _, field := range []string{"dispatch", "relay", "event", "handoff"} {
		raw := []byte(`{"content":"hi","` + field + `":{"source":"automation"}}`)
		if _, err := DecodeSend(raw); err == nil {
			t.Fatalf("%s was accepted", field)
		}
	}
}
