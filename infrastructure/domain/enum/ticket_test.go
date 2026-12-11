package enum

import "testing"

func TestTicketEnumRoundtrips(t *testing.T) {
	for _, v := range TicketKinds() {
		if got, ok := ParseTicketKind(v.String()); !ok || got != v {
			t.Fatalf("TicketKind %q roundtrip failed", v)
		}
	}
	for _, v := range TicketStatuses() {
		if got, ok := ParseTicketStatus(v.String()); !ok || got != v {
			t.Fatalf("TicketStatus %q roundtrip failed", v)
		}
	}
	for _, v := range TicketPriorities() {
		if got, ok := ParseTicketPriority(v.String()); !ok || got != v {
			t.Fatalf("TicketPriority %q roundtrip failed", v)
		}
	}
	for _, v := range []TicketActivityKind{TicketActivityCreated, TicketActivityEdited, TicketActivityStatus, TicketActivityPriority, TicketActivityTicketKind, TicketActivityLabels, TicketActivityAssigned, TicketActivityBlocked, TicketActivityArchived, TicketActivityRestored, TicketActivityCommented, TicketActivityAttached, TicketActivityDetached} {
		if got, ok := ParseTicketActivityKind(v.String()); !ok || got != v {
			t.Fatalf("TicketActivityKind %q roundtrip failed", v)
		}
	}
	for _, bad := range []string{"", "unknown", "in-progress"} {
		if _, ok := ParseTicketStatus(bad); ok {
			t.Fatalf("ParseTicketStatus(%q) accepted an unknown value", bad)
		}
	}
}

func TestTicketStatusCanceledParsesAndListsLast(t *testing.T) {
	if got, ok := ParseTicketStatus("canceled"); !ok || got != TicketStatusCanceled {
		t.Fatalf("ParseTicketStatus(canceled) = %q, %v", got, ok)
	}
	statuses := TicketStatuses()
	if len(statuses) != 6 || statuses[len(statuses)-1] != TicketStatusCanceled {
		t.Fatalf("TicketStatuses() = %v", statuses)
	}
}
