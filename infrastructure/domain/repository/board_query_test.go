package repository

import "testing"

func TestTicketQueryRef(t *testing.T) {
	for _, tc := range []struct {
		q    string
		want int
		ok   bool
	}{
		{"#12", 12, true},
		{"12", 12, true},
		{"  #7  ", 7, true},
		{"#1", 1, true},
		{"#0", 0, false},
		{"0", 0, false},
		{"00", 0, false},
		{"#00", 0, false},
		{"#012", 0, false},
		{"012", 0, false},
		{"#12abc", 0, false},
		{"12 login", 0, false},
		{"login #12", 0, false},
		{"#", 0, false},
		{"", 0, false},
		{"  ", 0, false},
		{"#-1", 0, false},
		{"#+1", 0, false},
		{"tk_abc", 0, false},
		{"#١٢", 0, false}, // non-ASCII digits are not a ref
	} {
		if got, ok := TicketQueryRef(tc.q); got != tc.want || ok != tc.ok {
			t.Errorf("TicketQueryRef(%q) = %d, %v; want %d, %v", tc.q, got, ok, tc.want, tc.ok)
		}
	}
}

func TestTicketQueryNumbers(t *testing.T) {
	for _, tc := range []struct {
		q    string
		want []int
	}{
		{"12 login", []int{12}},
		{"see #12 and #7", []int{12, 7}},
		{"login", nil},
		{"", nil},
		{"12abc 5", []int{5}},  // "12abc" is one alphanumeric token, not a number
		{"0 007", []int{7}},    // zero is not a ticket; "007" still parses to 7
		{"#12 #12", []int{12}}, // duplicates collapse
		{"1.5", []int{1, 5}},   // punctuation splits tokens
	} {
		got := TicketQueryNumbers(tc.q)
		if len(got) != len(tc.want) {
			t.Errorf("TicketQueryNumbers(%q) = %v; want %v", tc.q, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("TicketQueryNumbers(%q) = %v; want %v", tc.q, got, tc.want)
				break
			}
		}
	}
}
