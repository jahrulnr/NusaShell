package provider

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

// modelDTO projects read-only facts the strict write schema refuses; each
// one must also be dropped by stripModel in web/components/settings.js or
// a read→write round-trip fails every provider save. The sets are pinned
// exactly: a new read-only field fails here until both sides agree on it.
func TestModelReadOnlyFieldsAreKnown(t *testing.T) {
	readOnly := func(read, write reflect.Type) []string {
		writable := map[string]bool{}
		for field := range write.Fields() {
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if name != "" && name != "-" {
				writable[name] = true
			}
		}
		var out []string
		for field := range read.Fields() {
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if name != "" && name != "-" && !writable[name] {
				out = append(out, name)
			}
		}
		slices.Sort(out)
		return out
	}
	const stripHint = "a read-only model field must also be dropped by stripModel in web/components/settings.js, or every provider save fails"
	if got, want := readOnly(reflect.TypeFor[modelDTO](), reflect.TypeFor[modelInputBody]()),
		[]string{"away", "free", "listed", "variant"}; !slices.Equal(got, want) {
		t.Fatalf("modelDTO fields the write schema refuses = %v, want %v — %s", got, want, stripHint)
	}
	if got, want := readOnly(reflect.TypeFor[pricingDTO](), reflect.TypeFor[pricingInputBody]()),
		[]string{"requestUsd"}; !slices.Equal(got, want) {
		t.Fatalf("pricingDTO fields the write schema refuses = %v, want %v — %s", got, want, stripHint)
	}
}
