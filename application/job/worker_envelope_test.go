package job

import (
	"context"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func envelopeSchema(t *testing.T, name string, readOnly bool) valueobject.ToolSchema {
	t.Helper()
	var opts []valueobject.ToolSchemaOption
	if readOnly {
		opts = append(opts, valueobject.ReadOnly())
	}
	s, err := valueobject.NewToolSchema(name, "", nil, true, enum.ToolPermissionAgent, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// A worker room's read envelope keeps exactly the schemas that declare
// themselves incapable of mutation; everything else — including tools a
// contact grant or allowlist would otherwise admit — fails closed.
func TestReadEnvelopeKeepsOnlyDeclaredReads(t *testing.T) {
	ctx := service.WithReadEnvelope(context.Background())
	for _, tc := range []struct {
		name string
		ro   bool
		want bool
	}{
		{"read_file", true, true},
		{"search", true, true},
		{"read_skill", true, true},
		{"ask_owner", true, true},
		{"conversation_read", true, true}, // catalog-declared readOnly
		{"write_file", false, false},
		{"apply_patch", false, false},
		{"exec", false, false},
		{"skill_manage", false, false},
		{"conversation_send", false, false},
		{"conversation_spawn", false, false},
		{"board_create", false, false},
		{"memory_save", false, false},
		{"browser_click", false, false},
		{"generate_image", false, false},
		{"undeclared_new_tool", false, false}, // fails closed by default
	} {
		if got := restrictedToolAllowed(ctx, envelopeSchema(t, tc.name, tc.ro)); got != tc.want {
			t.Errorf("restrictedToolAllowed(%q, readOnly=%v) = %v, want %v", tc.name, tc.ro, got, tc.want)
		}
	}
}

// Without the envelope bound, an undeclared schema is judged by the
// ordinary gates alone — the flag is the only thing the envelope adds.
func TestReadEnvelopeUnboundIsUnrestricted(t *testing.T) {
	ctx := context.Background()
	if !restrictedToolAllowed(ctx, envelopeSchema(t, "write_file", false)) {
		t.Fatal("an unbound context must not apply the read envelope")
	}
}
